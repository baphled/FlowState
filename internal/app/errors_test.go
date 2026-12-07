package app

import (
	"fmt"

	"github.com/baphled/flowstate/internal/session"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ErrorCode for the hook errors", func() {
	It("maps ErrHookRefused onto hook_refused", func() {
		Expect(ErrorCode(ErrHookRefused)).To(Equal(CodeHookRefused))
	})
	It("maps a wrapped ErrHookRefused onto hook_refused", func() {
		Expect(ErrorCode(fmt.Errorf("hook h1: %w", ErrHookRefused))).To(Equal("hook_refused"))
	})
	It("maps ErrHookStop onto hook_stop", func() {
		Expect(ErrorCode(ErrHookStop)).To(Equal(CodeHookStop))
	})
	It("maps a wrapped ErrHookStop onto hook_stop", func() {
		Expect(ErrorCode(fmt.Errorf("hook h1: %w", ErrHookStop))).To(Equal("hook_stop"))
	})
	It("keeps budget_exceeded when ErrBudgetExceeded wraps ErrHookStop", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrBudgetExceeded, ErrHookStop))).To(Equal(CodeBudgetExceeded))
	})
	It("keeps budget_exceeded when ErrHookStop wraps ErrBudgetExceeded", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrHookStop, ErrBudgetExceeded))).To(Equal(CodeBudgetExceeded))
	})
	It("keeps max_turns when ErrMaxTurns and ErrHookStop are joined", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrHookStop, ErrMaxTurns))).To(Equal(CodeMaxTurns))
	})
	It("keeps output_truncated when ErrOutputTruncated and ErrHookStop are joined", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrHookStop, ErrOutputTruncated))).To(Equal(CodeOutputTruncated))
	})
	It("keeps usage when ErrHookRefused and ErrUsage are joined", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrHookRefused, session.ErrUsage))).To(Equal(CodeUsage))
	})
})

// PLAN-RUN-001 R1a: the job refusals must not fall to ErrorCode's default arm, which the serve ports render as 500.
var _ = DescribeTable("ErrorCode for the job refusals",
	func(err error, code string) { Expect(ErrorCode(err)).To(Equal(code)) },
	Entry("job_not_found", ErrJobNotFound, CodeJobNotFound),
	Entry("command_conflict", ErrCommandConflict, CodeCommandConflict),
	Entry("job_cap_reached", ErrJobCapReached, CodeJobCapReached),
)

// ADR-013 packet 5d pins the terminal code's contract by driving the mapping with the sentinel itself: nothing
// produces ErrSkillRequired until packet 5c, the reminder turn.
var _ = Describe("ErrorCode for the skill_required error (ADR-013 packet 5d)", func() {
	It("maps ErrSkillRequired onto skill_required", func() {
		Expect(ErrorCode(ErrSkillRequired)).To(Equal(CodeSkillRequired))
	})
	It("maps a wrapped ErrSkillRequired onto skill_required", func() {
		Expect(ErrorCode(fmt.Errorf("%w: tdd was not loaded after the reminder", ErrSkillRequired))).To(Equal("skill_required"))
	})
	It("reports skill_required, not max_turns, when the last permitted turn was text-only", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrMaxTurns, ErrSkillRequired))).To(Equal(CodeSkillRequired))
	})
	It("reports skill_required, not max_turns, whichever order the producer joins them in", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrSkillRequired, ErrMaxTurns))).To(Equal(CodeSkillRequired))
	})
	It("keeps budget_exceeded when a budget stop is joined with ErrSkillRequired", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrBudgetExceeded, ErrSkillRequired))).To(Equal(CodeBudgetExceeded))
	})
	It("reports skill_required when ErrOutputTruncated is joined with it", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrOutputTruncated, ErrSkillRequired))).To(Equal(CodeSkillRequired))
	})
	It("reports skill_required when a hook stop is joined with it", func() {
		Expect(ErrorCode(fmt.Errorf("%w: %w", ErrHookStop, ErrSkillRequired))).To(Equal(CodeSkillRequired))
	})
})
