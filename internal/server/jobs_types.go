package server

import "encoding/json"

// cancelRequestBody is the optional POST /sessions/{id}/cancel body (schemas/http.json session-cancel-request).
// JobID is the raw job_id member, empty only when the member is absent: a present one, "" or null included, is bytes
// the handler must refuse unless they decode to one non-empty string, since absent means cancelling the whole session.
type cancelRequestBody struct {
	JobID json.RawMessage `json:"job_id"`
}
