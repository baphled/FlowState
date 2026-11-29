package zai_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/provider/zai"
)

// failureOf returns the typed failure in err's chain, panicking when there is none.
func failureOf(err error) *provider.Failure {
	var f *provider.Failure
	if !errors.As(err, &f) {
		panic(fmt.Sprintf("no provider.Failure in %v", err))
	}
	return f
}

// routeReply makes a route answer with one failing response and returns the Chat error.
func routeReply(route string, status int, code string, header http.Header) error {
	body := fmt.Sprintf(`{"error":{"code":%q,"message":"m"}}`, code)
	if route == "anthropic" {
		body = fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":"m"}}`, code)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	DeferCleanup(srv.Close)
	_, err := overflowRoutes[route](srv.URL).Chat(context.Background(), &provider.ChatRequest{})
	return err
}

func sseFailure(events string) error {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(events))
	}))
	DeferCleanup(srv.Close)
	p := zai.New("k", zai.WithBaseURL(srv.URL), zai.WithCoding(), zai.WithCodingRoute("anthropic"))
	var got error
	for ev := range p.Stream(context.Background(), &provider.ChatRequest{}) {
		if ev.Err != nil {
			got = ev.Err
		}
	}
	return got
}

var routes = []string{"plain", "coding", "anthropic"}

var _ = Describe("Failure classes on every route", func() {
	for _, route := range routes {
		Describe("the "+route+" route", func() {
			DescribeTable("assigns the class its status evidences",
				func(status int, want provider.Class) {
					Expect(failureOf(routeReply(route, status, "x", nil)).Class).To(Equal(want))
				},
				Entry("429 is rate_limit", 429, provider.ClassRateLimit),
				Entry("402 is quota", 402, provider.ClassQuota),
				Entry("500 is overloaded", 500, provider.ClassOverloaded),
				Entry("503 is overloaded", 503, provider.ClassOverloaded),
				Entry("529 is overloaded", 529, provider.ClassOverloaded),
				Entry("408 is transport", 408, provider.ClassTransport),
				Entry("401 is auth", 401, provider.ClassAuth),
				Entry("403 is auth", 403, provider.ClassAuth),
				Entry("404 is invalid_request", 404, provider.ClassInvalidRequest),
				Entry("422 is invalid_request", 422, provider.ClassInvalidRequest),
				Entry("400 without overflow evidence is invalid_request", 400, provider.ClassInvalidRequest),
				Entry("409 is unclassified", 409, provider.ClassUnclassified),
			)

			It("keeps the HTTP status", func() {
				Expect(failureOf(routeReply(route, 529, "x", nil)).Status).To(Equal(529))
			})

			It("keeps the APIError reachable", func() {
				var apiErr *zai.APIError
				Expect(errors.As(routeReply(route, 429, "x", nil), &apiErr)).To(BeTrue())
			})

			It("keeps ErrUnauthorized matchable on a 401", func() {
				Expect(routeReply(route, 401, "x", nil)).To(MatchError(zai.ErrUnauthorized))
			})

			It("keeps ErrContextOverflow matchable on a 413", func() {
				Expect(routeReply(route, 413, "x", nil)).To(MatchError(provider.ErrContextOverflow))
			})

			It("classes a 413 as context_overflow, ahead of the status table", func() {
				Expect(failureOf(routeReply(route, 413, "x", nil)).Class).To(Equal(provider.ClassContextOverflow))
			})

			It("reads Retry-After seconds", func() {
				err := routeReply(route, 429, "x", http.Header{"Retry-After": {"12"}})
				Expect(failureOf(err).RetryAfter).To(Equal(12 * time.Second))
			})

			It("clamps a huge Retry-After", func() {
				err := routeReply(route, 429, "x", http.Header{"Retry-After": {"999999999"}})
				Expect(failureOf(err).RetryAfter).To(Equal(provider.MaxRetryAfter))
			})

			It("has no RetryAfter without the header", func() {
				Expect(failureOf(routeReply(route, 429, "x", nil)).RetryAfter).To(BeZero())
			})
		})
	}

	DescribeTable("a 400 that says the context was exceeded is ErrContextOverflow, not invalid_request",
		func(route, code, message string) {
			err := overflowFailure(route, 400, code, message)
			Expect(failureOf(err).Class).To(Equal(provider.ClassContextOverflow))
		},
		Entry("plain, 1261", "plain", "1261", "Prompt exceeds max length"),
		Entry("anthropic, prompt is too long", "anthropic", "invalid_request_error", "prompt is too long: 9 > 8"),
	)

	It("still returns ErrContextOverflow for an overflow 400", func() {
		Expect(overflowFailure("plain", 400, "1261", "Prompt exceeds max length")).To(MatchError(provider.ErrContextOverflow))
	})

	Describe("z.ai business codes on a 429", func() {
		DescribeTable("class",
			func(route, code string, want provider.Class) {
				Expect(failureOf(routeReply(route, 429, code, nil)).Class).To(Equal(want))
			},
			Entry("1113 on the plain route is quota", "plain", "1113", provider.ClassQuota),
			Entry("1113 on the coding route is quota", "coding", "1113", provider.ClassQuota),
			Entry("1302 on the plain route is rate_limit", "plain", "1302", provider.ClassRateLimit),
			Entry("1302 on the coding route is rate_limit", "coding", "1302", provider.ClassRateLimit),
			Entry("another code is rate_limit", "plain", "1308", provider.ClassRateLimit),
		)

		DescribeTable("persistence",
			func(code string, want bool) {
				Expect(failureOf(routeReply("plain", 429, code, nil)).Persist).To(Equal(want))
			},
			Entry("1113 is this run only", "1113", false),
			Entry("1302 may be persisted", "1302", true),
		)

		It("persists a 402 quota", func() {
			Expect(failureOf(routeReply("plain", 402, "x", nil)).Persist).To(BeTrue())
		})

		It("does not treat 1113 on another status as quota", func() {
			Expect(failureOf(routeReply("plain", 500, "1113", nil)).Class).To(Equal(provider.ClassOverloaded))
		})
	})

	Describe("in-stream error events", func() {
		event := func(typ string) string {
			return `data: {"type":"error","error":{"type":"` + typ + `","message":"m"}}` + "\n\n"
		}

		DescribeTable("class by Anthropic type",
			func(typ string, want provider.Class) {
				Expect(failureOf(sseFailure(event(typ))).Class).To(Equal(want))
			},
			Entry("overloaded_error", "overloaded_error", provider.ClassOverloaded),
			Entry("rate_limit_error", "rate_limit_error", provider.ClassRateLimit),
			Entry("api_error", "api_error", provider.ClassTransport),
			Entry("authentication_error", "authentication_error", provider.ClassAuth),
			Entry("permission_error", "permission_error", provider.ClassAuth),
			Entry("invalid_request_error", "invalid_request_error", provider.ClassInvalidRequest),
			Entry("not_found_error", "not_found_error", provider.ClassUnclassified),
			Entry("an unknown type", "weird_error", provider.ClassUnclassified),
		)

		It("carries no HTTP status", func() {
			Expect(failureOf(sseFailure(event("overloaded_error"))).Status).To(BeZero())
		})

		It("keeps the message", func() {
			Expect(sseFailure(event("overloaded_error"))).To(MatchError("zai: stream error overloaded_error: m"))
		})

		It("types a stream cut before message_stop as transport", func() {
			Expect(failureOf(sseFailure("")).Class).To(Equal(provider.ClassTransport))
		})

		It("keeps ErrStreamEnded matchable on a cut stream", func() {
			Expect(sseFailure("")).To(MatchError(zai.ErrStreamEnded))
		})

		It("does not persist a transport failure", func() {
			Expect(failureOf(sseFailure("")).Persist).To(BeFalse())
		})
	})

	Describe("a request that never gets a response", func() {
		closedRoute := func() error {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			url := srv.URL
			srv.Close()
			_, err := zai.New("k", zai.WithBaseURL(url)).Chat(context.Background(), &provider.ChatRequest{})
			return err
		}

		It("is transport when the connection is refused", func() {
			Expect(failureOf(closedRoute()).Class).To(Equal(provider.ClassTransport))
		})

		It("keeps the net error reachable", func() {
			var netErr interface{ Timeout() bool }
			Expect(errors.As(closedRoute(), &netErr)).To(BeTrue())
		})

		It("is not classified when the run's own context was cancelled", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			DeferCleanup(srv.Close)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := zai.New("k", zai.WithBaseURL(srv.URL)).Chat(ctx, &provider.ChatRequest{})
			var f *provider.Failure
			Expect(errors.As(err, &f)).To(BeFalse())
		})

		It("still matches context.Canceled when the run's own context was cancelled", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			DeferCleanup(srv.Close)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := zai.New("k", zai.WithBaseURL(srv.URL)).Chat(ctx, &provider.ChatRequest{})
			Expect(err).To(MatchError(context.Canceled))
		})
	})

	It("gives an error with no evidence no class", func() {
		_, err := zai.New("", zai.WithBaseURL("http://127.0.0.1:1")).Chat(context.Background(), &provider.ChatRequest{})
		var f *provider.Failure
		Expect(errors.As(err, &f)).To(BeFalse())
	})
})

// cutBody serves data, then calls onEOF and reports io.EOF: a connection that closed cleanly.
type cutBody struct {
	r     io.Reader
	onEOF func()
}

func (b *cutBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if errors.Is(err, io.EOF) {
		b.onEOF()
	}
	return n, err
}

func (b *cutBody) Close() error { return nil }

type cutTransport struct {
	data  string
	onEOF func()
}

func (t cutTransport) RoundTrip(*http.Request) (*http.Response, error) {
	body := &cutBody{r: strings.NewReader(t.data), onEOF: t.onEOF}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}, nil
}

// openAIStream runs one OpenAI-style stream of sse on a route whose body ends in EOF, and returns
// the events and errors seen. onEOF runs when the body reaches EOF.
func openAIStream(ctx context.Context, route, sse string, onEOF func()) (events []provider.StreamEvent, errs []error) {
	opts := []zai.Option{zai.WithClient(&http.Client{Transport: cutTransport{data: sse, onEOF: onEOF}})}
	if route == "coding" {
		opts = append(opts, zai.WithCoding())
	}
	for ev := range zai.New("k", opts...).Stream(ctx, &provider.ChatRequest{}) {
		events = append(events, ev)
		if ev.Err != nil {
			errs = append(errs, ev.Err)
		}
	}
	return events, errs
}

var _ = Describe("OpenAI-style streams cut before [DONE]", func() {
	const text = `data: {"choices":[{"delta":{"content":"hi"}}]}` + "\n"
	const finish = `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n"
	noop := func() {}
	for _, route := range []string{"plain", "coding"} {
		Describe("the "+route+" route", func() {
			It("types EOF after content as transport", func() {
				_, errs := openAIStream(context.Background(), route, text, noop)
				if len(errs) != 1 {
					panic(fmt.Sprintf("want one error, got %v", errs))
				}
				Expect(failureOf(errs[0]).Class).To(Equal(provider.ClassTransport))
			})

			It("keeps ErrStreamEnded matchable on EOF after content", func() {
				_, errs := openAIStream(context.Background(), route, text, noop)
				Expect(errs).To(ContainElement(MatchError(zai.ErrStreamEnded)))
			})

			It("types EOF after a finish_reason chunk without [DONE] as transport", func() {
				_, errs := openAIStream(context.Background(), route, text+finish, noop)
				Expect(errs).To(ContainElement(MatchError(zai.ErrStreamEnded)))
			})

			It("does not persist the transport failure", func() {
				_, errs := openAIStream(context.Background(), route, text, noop)
				if len(errs) != 1 {
					panic(fmt.Sprintf("want one error, got %v", errs))
				}
				Expect(failureOf(errs[0]).Persist).To(BeFalse())
			})

			It("keeps a stream that ends with [DONE] clean", func() {
				_, errs := openAIStream(context.Background(), route, text+finish+"data: [DONE]\n", noop)
				Expect(errs).To(BeEmpty())
			})

			It("leaves a zero-event EOF unchanged", func() {
				_, errs := openAIStream(context.Background(), route, "", noop)
				Expect(errs).To(BeEmpty())
			})

			It("does not type a cancelled run context as transport", func() {
				// The send of a late error races ctx.Done, so repeat until a typed one would show.
				typed := 0
				for range 200 {
					ctx, cancel := context.WithCancel(context.Background())
					_, errs := openAIStream(ctx, route, text, cancel)
					cancel()
					var f *provider.Failure
					if errors.As(errors.Join(errs...), &f) {
						typed++
					}
				}
				Expect(typed).To(BeZero())
			})
		})
	}
})
