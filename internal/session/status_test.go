package session

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CheckStatus", func() {
	DescribeTable("accepts no filter and every status in the closed set",
		func(status string) {
			Expect(CheckStatus(status)).NotTo(HaveOccurred())
		},
		Entry("no filter", ""),
		Entry("active", "active"),
		Entry("paused", "paused"),
		Entry("completed", "completed"),
		Entry("cancelled", "cancelled"),
		Entry("failed", "failed"),
	)

	It("agrees with the set List filters on", func() {
		for status := range validStatusFilters {
			Expect(CheckStatus(status)).NotTo(HaveOccurred())
		}
	})

	It("answers ErrUsage for an unknown status", func() {
		err := CheckStatus("banana")
		Expect(err).To(MatchError(ErrUsage))
	})

	It("matches the status exactly, refusing a case variant of a valid one", func() {
		err := CheckStatus("Active")
		Expect(err).To(MatchError(ErrUsage))
	})

	It("names the refused status in the error", func() {
		err := CheckStatus("banana")
		Expect(err).To(MatchError(ContainSubstring(`"banana"`)))
	})
})
