package anthropic_test

import (
	"net/http"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/goleak"
)

func TestAnthropic(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Anthropic Provider Suite")
}

// Ginkgo's output interceptor (--procs>1) starts these two goroutines at the start of every node,
// including AfterSuite, after the baseline was taken.
const (
	ginkgoInterceptorSelect = "github.com/onsi/ginkgo/v2/internal.(*genericOutputInterceptor).ResumeIntercepting.func1"
	ginkgoInterceptorCopy   = "github.com/onsi/ginkgo/v2/internal.(*genericOutputInterceptor).ResumeIntercepting.func1.1"
)

var leakBaseline goleak.Option

var _ = BeforeSuite(func() { leakBaseline = goleak.IgnoreCurrent() })

var _ = AfterSuite(func() {
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	err := goleak.Find(leakBaseline,
		goleak.IgnoreAnyFunction(ginkgoInterceptorSelect),
		goleak.IgnoreAnyFunction(ginkgoInterceptorCopy),
	)
	Expect(err).NotTo(HaveOccurred())
})
