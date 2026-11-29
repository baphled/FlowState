package provider

import (
	"errors"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Failure", func() {
	var (
		inner error
		fail  *Failure
	)

	BeforeEach(func() {
		inner = errors.New("adapter: boom")
		fail = NewFailure(ClassRateLimit, http.StatusTooManyRequests, inner)
	})

	It("keeps the adapter's error matchable with errors.Is", func() {
		Expect(errors.Is(fail, inner)).To(BeTrue())
	})

	It("keeps a sentinel the adapter's error unwraps to matchable", func() {
		wrapped := NewFailure(ClassContextOverflow, 400, &sentinelErr{})
		Expect(errors.Is(wrapped, ErrContextOverflow)).To(BeTrue())
	})

	It("keeps the adapter's error reachable with errors.As", func() {
		var got *sentinelErr
		Expect(errors.As(NewFailure(ClassAuth, 401, &sentinelErr{}), &got)).To(BeTrue())
	})

	It("has the adapter's message as its own", func() {
		Expect(fail.Error()).To(Equal("adapter: boom"))
	})

	It("rewraps with the same class", func() {
		Expect(fail.Rewrap(errors.New("other")).Class).To(Equal(ClassRateLimit))
	})

	It("rewraps with the new error's text", func() {
		Expect(fail.Rewrap(errors.New("other")).Error()).To(Equal("other"))
	})

	It("rewraps without changing the original", func() {
		_ = fail.Rewrap(errors.New("other"))
		Expect(fail.Error()).To(Equal("adapter: boom"))
	})

	DescribeTable("persists by default only the classes whose cooldown may outlive the run",
		func(class Class, want bool) {
			Expect(NewFailure(class, 0, inner).Persist).To(Equal(want))
		},
		Entry("rate_limit", ClassRateLimit, true),
		Entry("quota", ClassQuota, true),
		Entry("overloaded", ClassOverloaded, true),
		Entry("transport", ClassTransport, false),
		Entry("auth", ClassAuth, false),
		Entry("context_overflow", ClassContextOverflow, false),
		Entry("invalid_request", ClassInvalidRequest, false),
		Entry("unclassified", ClassUnclassified, false),
	)
})

type sentinelErr struct{}

func (*sentinelErr) Error() string { return "typed" }
func (*sentinelErr) Unwrap() error { return ErrContextOverflow }

var _ = Describe("ClassForStatus", func() {
	DescribeTable("maps a status to its class",
		func(status int, want Class) {
			Expect(ClassForStatus(status)).To(Equal(want))
		},
		Entry("400", 400, ClassInvalidRequest),
		Entry("401", 401, ClassAuth),
		Entry("402", 402, ClassQuota),
		Entry("403", 403, ClassAuth),
		Entry("404", 404, ClassInvalidRequest),
		Entry("408", 408, ClassTransport),
		Entry("409 has no evidence", 409, ClassUnclassified),
		Entry("413", 413, ClassInvalidRequest),
		Entry("418 has no evidence", 418, ClassUnclassified),
		Entry("422", 422, ClassInvalidRequest),
		Entry("429", 429, ClassRateLimit),
		Entry("500", 500, ClassOverloaded),
		Entry("501 has no evidence", 501, ClassUnclassified),
		Entry("502", 502, ClassOverloaded),
		Entry("503", 503, ClassOverloaded),
		Entry("504", 504, ClassOverloaded),
		Entry("529", 529, ClassOverloaded),
		Entry("200 has no class", 200, ClassUnclassified),
	)
})

var now = time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)

var _ = Describe("ParseRetryAfter", func() {
	DescribeTable("reads seconds and HTTP-dates",
		func(value string, want time.Duration) {
			Expect(ParseRetryAfter(value, now)).To(Equal(want))
		},
		Entry("seconds", "30", 30*time.Second),
		Entry("seconds with spaces", " 7 ", 7*time.Second),
		Entry("zero", "0", time.Duration(0)),
		Entry("a future HTTP-date", now.Add(90*time.Second).Format(http.TimeFormat), 90*time.Second),
		Entry("a past HTTP-date is zero", now.Add(-time.Minute).Format(http.TimeFormat), time.Duration(0)),
		Entry("an empty value", "", time.Duration(0)),
		Entry("junk", "soon", time.Duration(0)),
		Entry("a fraction", "1.5", time.Duration(0)),
	)

	DescribeTable("never returns a negative delay",
		func(value string) {
			Expect(ParseRetryAfter(value, now)).To(BeNumerically(">=", 0))
		},
		Entry("negative seconds", "-30"),
		Entry("a very negative number", "-99999999999999999999999"),
	)

	DescribeTable("clamps to MaxRetryAfter",
		func(value string) {
			Expect(ParseRetryAfter(value, now)).To(Equal(MaxRetryAfter))
		},
		Entry("seconds over the cap", "86400"),
		Entry("one second over the cap", "3601"),
		Entry("seconds beyond int64", "99999999999999999999999"),
		Entry("seconds that would overflow a Duration", "9223372036"),
		Entry("an HTTP-date far in the future", now.Add(240*time.Hour).Format(http.TimeFormat)),
	)

	It("keeps a value exactly at the cap", func() {
		Expect(ParseRetryAfter("3600", now)).To(Equal(time.Hour))
	})
})
