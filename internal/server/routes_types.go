package server

// Route is one row of the HTTP route table (routes.go): the method and
// ServeMux pattern Handler() serves, the success statuses a well-formed
// request answers, and the schemas/http.json keys of its optional request
// body and of its success response. Every error answer shares the
// api-error key, whatever the route.
type Route struct {
	// Method is the one method the live handler serves on Pattern; any
	// other answers 405 usage.
	Method string
	// Pattern is the http.ServeMux pattern; {id} stands for a session id.
	Pattern string
	// Statuses are the HTTP statuses the route answers on its success
	// path; error statuses follow from the api-error code.
	Statuses []int
	// Request is the schemas/http.json key of the request body, or empty
	// when the route reads none.
	Request string
	// Response is the schemas/http.json key of the success body. For an
	// SSE route each data: frame but the closing status frame is one item
	// of the array schema.
	Response string
}
