package server

import (
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The planned job routes of PLAN-RUN-001 R1a: schemas/http.json freezes their shapes (marked x-planned, which
// the route table already requires of a key with no row) and the three codes they add, until R1c serves them.
var _ = Describe("The planned job routes against schemas/http.json", func() {
	var (
		doc      map[string]any
		validate func(key string, v any) error
	)

	BeforeEach(func() {
		doc = readHTTPSchema()
		validate = schemaValidator(doc)
	})

	DescribeTable("answers each new code with its contract status",
		func(code string, want int) { Expect(statusByCode[code]).To(Equal(want)) },
		Entry("job_not_found with 404", "job_not_found", http.StatusNotFound),
		Entry("command_conflict with 409", "command_conflict", http.StatusConflict),
		Entry("job_cap_reached with 429", "job_cap_reached", http.StatusTooManyRequests),
	)

	DescribeTable("validates",
		func(key, body string) { Expect(validateJSON(key, body, validate)).NotTo(HaveOccurred()) },
		Entry("a full start request", "session-job-request", `{"command_id":"run.1:a-b","message":"hi","budget":5,"max_tokens":9,"max_turns":3}`),
		Entry("a start request with a command_id only", "session-job-request", `{"command_id":"c1"}`),
		Entry("a start response", "session-job", `{"job_id":"j1","session_id":"s1","command_id":"c1","state":"accepted","cursor":7}`),
		Entry("a status list", "session-jobs", `[{"job_id":"j1","session_id":"s1","command_id":"c1","state":"paused","cursor":7}]`),
		Entry("a cancel request naming a job", "session-cancel-request", `{"job_id":"j1"}`),
	)

	DescribeTable("rejects",
		func(key, body string) { Expect(validateJSON(key, body, validate)).To(HaveOccurred()) },
		Entry("a start request with a client-chosen job_id", "session-job-request", `{"command_id":"c1","job_id":"j1"}`),
		Entry("a start request without command_id", "session-job-request", `{"message":"hi"}`),
		Entry("an empty command_id", "session-job-request", `{"command_id":""}`),
		Entry("a command_id over 128 characters", "session-job-request", `{"command_id":"`+strings.Repeat("a", 129)+`"}`),
		Entry("a character outside the command_id charset", "session-job-request", `{"command_id":"run/1"}`),
		Entry("a message over the bound", "session-job-request", `{"command_id":"c1","message":"`+strings.Repeat("m", 65537)+`"}`),
		Entry("an explicit empty job_id", "session-cancel-request", `{"job_id":""}`),
		Entry("a null job_id", "session-cancel-request", `{"job_id":null}`),
	)

	Describe("the request bodies", func() {
		It("rejects a client-chosen job_id as an unknown field", func() {
			err := decodeStrict(strings.NewReader(`{"command_id":"c1","job_id":"j1"}`), &jobRequestBody{})
			Expect(err).To(MatchError(ContainSubstring(`"job_id"`)))
		})
		It("decodes the wire names into the typed command", func() {
			var req jobRequestBody
			must(decodeStrict(strings.NewReader(`{"command_id":"c1","message":"hi","budget":5,"max_tokens":9,"max_turns":3}`), &req))
			Expect(req).To(Equal(jobRequestBody{CommandID: "c1", Message: "hi", Budget: 5, MaxTokens: 9, MaxTurns: 3}))
		})
		DescribeTable("keeps a present job_id apart from an absent one",
			func(body string) {
				var req cancelRequestBody
				must(decodeStrict(strings.NewReader(body), &req))
				Expect(req.JobID).NotTo(BeEmpty())
			},
			Entry("an explicit empty string", `{"job_id":""}`),
			Entry("null", `{"job_id":null}`),
			Entry("a job id", `{"job_id":"j1"}`),
		)
		It("reads an absent job_id as no member", func() {
			var req cancelRequestBody
			must(decodeStrict(strings.NewReader(`{}`), &req))
			Expect(req.JobID).To(BeEmpty())
		})
	})
})
