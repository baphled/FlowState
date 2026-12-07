package server

import "encoding/json"

// jobRequestBody is the planned POST /sessions/{id}/jobs body (schemas/http.json session-job-request; R1c
// serves the route). It has no job_id: the server generates one, so a client-chosen job_id is an unknown field,
// 400 usage. A missing optional member decodes as the zero value, which the payload digest treats as absent.
type jobRequestBody struct {
	CommandID string `json:"command_id"`
	Message   string `json:"message"`
	Budget    int64  `json:"budget"`
	MaxTokens int64  `json:"max_tokens"`
	MaxTurns  int64  `json:"max_turns"`
}

// cancelRequestBody is the planned optional POST /sessions/{id}/cancel body (schemas/http.json session-cancel-request).
// JobID is the raw job_id member, empty only when the member is absent: a present one, "" or null included, is bytes
// the handler must refuse unless they decode to one non-empty string, since absent means cancelling the whole session.
type cancelRequestBody struct {
	JobID json.RawMessage `json:"job_id"`
}
