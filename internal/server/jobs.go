package server

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
)

// jobMessages are the constant messages the job routes and the SSE error frame answer for the durable job codes
// (PLAN-RUN-001 RUN-D7 conditions 2 to 4), in place of the port error's own text: a session_busy whose holder
// carries a host name, a pid and the unlock command, a cap refusal and a conflict that would echo a payload or
// its digest, and a job lookup that would tell a job of another session from an unknown one. They are the app's
// own fixed texts, so an unwrapped port error reads the same.
var jobMessages = map[string]string{
	"job_not_found":    "job_not_found: no job of this session has that id",
	"command_conflict": "command_conflict: command_id already accepted with a different payload",
	"session_busy":     "session_busy: a run or job already holds this session",
	"job_cap_reached":  "job_cap_reached: too many jobs are running; retry when one has finished",
}

// badJobBody and badCancelBody are the usage messages of a start or cancel body the route refuses, whatever
// is wrong with it.
const (
	badJobBody    = "invalid job body"
	badCancelBody = "invalid cancel body"
)

// jobWire translates the job DTO into its wire object.
func jobWire(j Job) jobBody {
	return jobBody(j)
}

// jobsRoute answers the two /sessions/{id}/jobs methods — GET for the
// jobs recorded in the session's log, POST to start one — and 405 usage
// otherwise. Both run on writeContext, never runContext: a job outlives
// its request, so neither a client disconnect nor shutdown may cut a
// port call short (REQ-RUN-01). A job port left nil, as serve leaves all
// three until it wires a job registry, answers 500 internal "job port not
// wired" to a request the route accepts, never a nil-func panic.
func (s *Server) jobsRoute(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			s.listJobsHandler(id)(w, r)
		case http.MethodPost:
			s.startJobHandler(id)(w, r)
		default:
			s.writeErrorStatus(w, http.StatusMethodNotAllowed, "usage", "method not allowed")
		}
	}
}

// listJobsHandler answers GET /sessions/{id}/jobs with the jobs recorded
// in the session's event log, oldest first, as the session-jobs array
// (schemas/http.json); a session without jobs answers []. An unknown
// session keeps the port's session_not_found.
func (s *Server) listJobsHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ports.SessionJobs == nil {
			s.writeErrorStatus(w, http.StatusInternalServerError, "internal", "job port not wired")
			return
		}
		jobs, err := s.ports.SessionJobs(writeContext(r), id)
		if err != nil {
			s.writeJobError(w, err)
			return
		}
		items := make([]jobBody, len(jobs))
		for i, j := range jobs {
			items[i] = jobWire(j)
		}
		s.writeJSON(w, http.StatusOK, items)
	}
}

// startJobHandler answers POST /sessions/{id}/jobs with the accepted job
// as 202 in the session-job shape (schemas/http.json), or the prior job
// of a command_id repeated with the same payload. The body is one JSON
// object sent as application/json (acceptJSON) whose members are exactly
// the command's (checkObject); the bounds of its values are the port's to
// enforce as usage errors. The command reaches the port on a detached
// context, so the job outlives the request whatever the client does.
func (s *Server) startJobHandler(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.acceptJSON(w, r) {
			return
		}
		data, ok := s.readJobBody(w, r, badJobBody)
		if !ok {
			return
		}
		var cmd JobCommand
		if !s.decodeObject(w, data, &cmd, badJobBody, "command_id", "message", "budget", "max_tokens", "max_turns", "swarm") ||
			!s.checkSwarmMember(w, data, cmd) {
			return
		}
		if s.ports.StartJob == nil { // the request is valid: the wiring is what is missing
			s.writeErrorStatus(w, http.StatusInternalServerError, "internal", "job port not wired")
			return
		}
		job, err := s.ports.StartJob(writeContext(r), id, cmd)
		if err != nil {
			s.writeJobError(w, err)
			return
		}
		s.writeJSON(w, http.StatusAccepted, jobWire(job))
	}
}

// checkSwarmMember holds the swarm member of a start body to the contract the top-level members already meet: its
// own members are exactly path and budget, spelled as written, once and never null, and it is exclusive with a
// message member, an empty one included, as the schema has it. A body that is not is 400 usage and reaches no port; ok is false once that answer is written.
func (s *Server) checkSwarmMember(w http.ResponseWriter, data []byte, cmd JobCommand) bool {
	if cmd.Swarm == nil {
		return true
	}
	var raw struct {
		Swarm   json.RawMessage `json:"swarm"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(data, &raw) != nil || checkObject(raw.Swarm, []string{"path", "budget"}) != nil || len(raw.Message) > 0 {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", badJobBody)
		return false
	}
	return true
}

// cancelTarget reads the POST /sessions/{id}/cancel body and names the
// job it targets. No bytes at all means the whole session, as it always
// has, and so does an empty JSON object, whose job_id is absent. Anything
// else is a job body and must meet the job POST contract (acceptJSON, then
// one JSON object whose only member is job_id): the route answers 400
// usage itself for a body that is not, cancelling nothing, where before
// R1c.1 every body was ignored and the whole session was cancelled. A
// refusal leaves ok false, the answer already written.
func (s *Server) cancelTarget(w http.ResponseWriter, r *http.Request) (jobID string, ok bool) {
	data, ok := s.readJobBody(w, r, badCancelBody)
	if !ok || len(data) == 0 {
		return "", ok
	}
	if !s.acceptJSON(w, r) {
		return "", false
	}
	var body cancelRequestBody
	if !s.decodeObject(w, data, &body, badCancelBody, "job_id") {
		return "", false
	}
	jobID, problem := cancelJobID(body)
	if problem != "" {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", problem)
		return "", false
	}
	return jobID, true
}

// cancelJobID reads the job a decoded cancel body names: "" when it names
// none (job_id is absent), the job id, or "" and the usage message when
// job_id is present but is not one non-empty string.
func cancelJobID(body cancelRequestBody) (jobID, problem string) {
	if len(body.JobID) == 0 {
		return "", ""
	}
	if json.Unmarshal(body.JobID, &jobID) != nil || jobID == "" {
		return "", "job_id must be a non-empty string"
	}
	return jobID, ""
}

// cancelJob answers a cancel that names a job with the session row the
// port read once the job's end is recorded. A refused cancel (a job of
// another session and an unknown job answer one body) goes no further
// than that port call, and a registry that is shutting down is 503
// unavailable (ErrServeClosing).
func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request, id, jobID string) {
	if s.ports.CancelJob == nil {
		s.writeErrorStatus(w, http.StatusInternalServerError, "internal", "job port not wired")
		return
	}
	sess, err := s.ports.CancelJob(writeContext(r), id, jobID)
	if err != nil {
		s.writeJobError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, sessionWire(sess))
}

// acceptJSON guards the job POST bodies (RUN-D7 condition 7). The request
// must carry Content-Type application/json, so a browser page cannot
// deliver a JSON body through a text/plain form POST. And while no token
// is configured it applies refuseCrossSite, as withCrossSiteGuard does for
// every state-changing route: with a token configured those headers are
// not consulted, because a page cannot attach the bearer to such a
// request without a CORS preflight the server never approves. A refused
// request is 400 usage and reaches no port.
func (s *Server) acceptJSON(w http.ResponseWriter, r *http.Request) bool {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		s.writeErrorStatus(w, http.StatusBadRequest, "usage", "Content-Type must be application/json")
		return false
	}
	if s.token == "" {
		if reason, refused := refuseCrossSite(r); refused {
			s.writeErrorStatus(w, http.StatusBadRequest, "usage", reason)
			return false
		}
	}
	return true
}

// readJobBody reads the request body through Handler's limit and answers
// an unreadable or over-limit one as 400 usage itself (an over-limit body
// names the limit); ok is false once an answer is written. A request
// built without a body reads as empty.
func (s *Server) readJobBody(w http.ResponseWriter, r *http.Request, message string) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		s.badBody(w, err, message)
		return nil, false
	}
	return data, true
}

// decodeObject strictly decodes data, the bytes of a request body, into
// dst as one JSON object whose every member is one of known (checkObject)
// and a value of the member's type (decodeStrict). It answers 400 usage
// itself when the data is not that and reports whether the handler may
// continue.
func (s *Server) decodeObject(w http.ResponseWriter, data []byte, dst any, message string, known ...string) bool {
	if checkObject(data, known) == nil && decodeStrict(bytes.NewReader(data), dst) == nil {
		return true
	}
	s.writeErrorStatus(w, http.StatusBadRequest, "usage", message)
	return false
}

// checkObject requires data to hold one JSON object whose every member is
// one of known, spelled exactly as written, given once and not null.
// encoding/json alone is looser than the schemas/http.json shapes: it
// matches a struct field whatever the case of its key, keeps the last of a
// repeated member and reads null as the zero value, so each of those would
// otherwise start a job or cancel a session on a body the schema forbids.
// What follows the object is decodeStrict's to refuse. It returns the
// first violation, or nil.
func checkObject(data []byte, known []string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("body must be a JSON object")
	}
	seen := make(map[string]bool, len(known))
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := tok.(string)
		if !slices.Contains(known, name) || seen[name] {
			return fmt.Errorf("member %q is unknown, misspelled or repeated", name)
		}
		seen[name] = true
		var value any
		if err := dec.Decode(&value); err != nil {
			return err
		}
		if value == nil {
			return fmt.Errorf("member %q is null", name)
		}
	}
	_, err := dec.Token()
	return err
}

// jobErrorBody is the contract body of a job port's error: errorBody's,
// except that a durable job code carries its constant message of
// jobMessages, never the port's own text.
func (s *Server) jobErrorBody(err error) apiError {
	body := s.errorBody(err)
	body.Message = cmp.Or(jobMessages[body.Code], body.Message)
	return body
}
