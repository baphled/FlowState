package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/store"
)

// jobRequest is the command the digest specs start from: c1, the message hi and budget 5.
const jobRequest = `{"command_id":"c1","budget":5,"message":"hi"}`

// jobCommand is jobRequest as the typed command.
func jobCommand() JobCommand { return JobCommand{CommandID: "c1", Message: "hi", Budget: 5} }

// digestOf is JobCommand.Digest of body's strictly decoded command: empty when the body does not decode or the
// command is invalid, so no digest is taken for a request the transport refuses.
func digestOf(body string) string {
	var cmd JobCommand
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cmd); err != nil {
		return ""
	}
	digest, err := cmd.Digest()
	if err != nil {
		return ""
	}
	return digest
}

// swarmAbs is an absolute path of the host ending in name, for a swarm command whose file is never read.
func swarmAbs(name string) string { return filepath.Join(os.TempDir(), "swarms", name) }

// fakeJobLog is a JobLogReader over records grouped by session, as the session logs are; err fails every read.
type fakeJobLog struct {
	jobs map[string][]Job
	err  error
}

// Jobs is the read of one session's log.
func (f *fakeJobLog) Jobs(_ context.Context, sessionID string) ([]Job, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.jobs[sessionID], nil
}

// jobLogs records j1 (c1, the digest of jobRequest, completed) in s1 and j2 (c2, accepted) in s2.
func jobLogs() *fakeJobLog {
	return &fakeJobLog{jobs: map[string][]Job{
		"s1": {{JobID: "j1", SessionID: "s1", CommandID: "c1", PayloadDigest: digestOf(jobRequest), State: JobCompleted, Cursor: 7}},
		"s2": {{JobID: "j2", SessionID: "s2", CommandID: "c2", State: JobAccepted, Cursor: 9}},
	}}
}

// leaseHolder is a holder value carrying a host name, a pid and the unlock command, as the store reports one.
func leaseHolder() error {
	return &store.SessionBusyError{Item: "exec:s1", Owner: "run:1", Host: "workbox", Pid: 4242,
		AcquiredAtUTC: "2026-12-07T10:00:00Z"}
}

var _ = Describe("JobCommand", func() {
	DescribeTable("refuses as usage",
		func(cmd JobCommand) { Expect(ErrorCode(cmd.Validate())).To(Equal(CodeUsage)) },
		Entry("a missing command_id", JobCommand{}),
		Entry("a command_id over 128 characters", JobCommand{CommandID: strings.Repeat("a", MaxJobCommandIDChars+1)}),
		Entry("a character outside the charset", JobCommand{CommandID: "run/1"}),
		Entry("a message over the bound", JobCommand{CommandID: "c1", Message: strings.Repeat("m", MaxJobMessageChars+1)}),
		Entry("a negative budget", JobCommand{CommandID: "c1", Budget: -1}),
		Entry("a negative max_tokens", JobCommand{CommandID: "c1", MaxTokens: -1}),
		Entry("a max_turns over the limit", JobCommand{CommandID: "c1", MaxTurns: MaxTurnsLimit + 1}),
		Entry("a swarm with a message", JobCommand{CommandID: "c1", Message: "hi", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 5}}),
		Entry("a swarm with a limit of the command's own", JobCommand{CommandID: "c1", MaxTurns: 2, Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 5}}),
		Entry("a swarm with a zero budget", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml")}}),
		Entry("a swarm with a negative budget", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: -1}}),
		Entry("a swarm with no path", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Budget: 5}}),
		Entry("a swarm with a relative path", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: "m.yaml", Budget: 5}}),
		Entry("a swarm with a path over 4096 bytes", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs(strings.Repeat("p", MaxSwarmPathBytes)), Budget: 5}}),
	)
	DescribeTable("accepts the bounds",
		func(cmd JobCommand) { Expect(cmd.Validate()).NotTo(HaveOccurred()) },
		Entry("a command_id of 128 characters", JobCommand{CommandID: strings.Repeat("a", MaxJobCommandIDChars)}),
		Entry("every character of the charset", JobCommand{CommandID: "aZ9._:-"}),
		Entry("a message at the bound", JobCommand{CommandID: "c1", Message: strings.Repeat("é", MaxJobMessageChars)}),
		Entry("the largest max_turns", JobCommand{CommandID: "c1", MaxTurns: MaxTurnsLimit}),
	)
	It("accepts a swarm command", func() {
		Expect(JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 5}}.Validate()).To(Succeed())
	})
	It("accepts a swarm path of 4096 bytes", func() {
		path := swarmAbs(strings.Repeat("p", MaxSwarmPathBytes-len(swarmAbs("p"))+1))
		Expect(JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: path, Budget: 5}}.Validate()).To(Succeed())
	})
	It("takes no digest for an invalid command", func() {
		digest, _ := JobCommand{}.Digest()
		Expect(digest).To(BeEmpty())
	})

	Describe("Digest", func() {
		It("is the hex SHA-256 of the canonical text", func() {
			sum := sha256.Sum256([]byte(jobDigestDomain + "budget=5\nmessage:hi"))
			Expect(digestOf(jobRequest)).To(Equal(hex.EncodeToString(sum[:])))
		})
		It("is the hex SHA-256 of the canonical text with every limit set, in their recorded order", func() {
			sum := sha256.Sum256([]byte(jobDigestDomain + "budget=5\nmax_tokens=7\nmax_turns=3\nmessage:hi"))
			Expect(digestOf(`{"command_id":"c1","message":"hi","budget":5,"max_tokens":7,"max_turns":3}`)).To(Equal(hex.EncodeToString(sum[:])))
		})
		DescribeTable("is equal for requests that differ only on the wire",
			func(a, b string) { Expect(digestOf(a)).To(Equal(digestOf(b))) },
			Entry("in field order", jobRequest, `{"message":"hi","budget":5,"command_id":"c1"}`),
			Entry("in whitespace", jobRequest, "{\n  \"command_id\": \"c1\",\n  \"budget\": 5,\n  \"message\": \"hi\"\n}"),
			Entry("in JSON escapes", jobRequest, `{"command_id":"c1","budget":5,"mes\u0073age":"h\u0069"}`),
			Entry("in an absent and a zero budget", `{"command_id":"c1","message":"hi"}`, `{"command_id":"c1","message":"hi","budget":0}`),
			Entry("in absent and zero max_tokens and max_turns", `{"command_id":"c1"}`, `{"command_id":"c1","max_tokens":0,"max_turns":0}`),
		)
		DescribeTable("changes with each behaviour-affecting field",
			func(changed string) { Expect(digestOf(changed)).NotTo(Equal(digestOf(jobRequest))) },
			Entry("message", `{"command_id":"c1","budget":5,"message":"ho"}`),
			Entry("budget", `{"command_id":"c1","budget":6,"message":"hi"}`),
			Entry("max_tokens", `{"command_id":"c1","budget":5,"message":"hi","max_tokens":9}`),
			Entry("max_turns", `{"command_id":"c1","budget":5,"message":"hi","max_turns":9}`),
		)
		// Computed from the base implementation's canonical text: a command without a swarm digests as it did before
		// R1i, so a retry of a job accepted before the upgrade still finds that job.
		DescribeTable("of a command without a swarm equals the digest the base implementation took",
			func(cmd JobCommand, want string) { Expect(cmd.Digest()).To(Equal(want)) },
			Entry("with a command_id only", JobCommand{CommandID: "c1"}, "902fc41c726e88bac14583e68b88bf847720d4c36e8a523a1fb5345ffc18bfb5"),
			Entry("with a budget and a message", jobCommand(), "10abcb2c39694f3e6d8ff34be2125e0533a62b562869106d6dc6959badfb56d4"),
			Entry("with every limit", JobCommand{CommandID: "c1", Message: "hi", Budget: 5, MaxTokens: 7, MaxTurns: 3},
				"0d625a28c620af5bf3ce6860cb1abbee47ba0482244624793a2025e40a0bfecf"),
			Entry("with a multi-line non-ASCII message", JobCommand{CommandID: "c9", MaxTurns: 1000, Message: "héllo\nwörld"},
				"a4aa34aca781ede36252cd1987b20744af2dd86d1fbde09f7aaa782cf5031a87"),
		)
		It("of a swarm command is the hex SHA-256 of the canonical text with the swarm lines", func() {
			cmd := JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 5}}
			sum := sha256.Sum256([]byte(fmt.Sprintf("%sswarm_path=%q\nswarm_budget=5\nmessage:", jobDigestDomain, swarmAbs("m.yaml"))))
			Expect(cmd.Digest()).To(Equal(hex.EncodeToString(sum[:])))
		})
		DescribeTable("of a swarm command differs from the base command's, and changes with",
			func(other JobCommand) {
				base := JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 5}}
				Expect(other.Digest()).NotTo(Equal(must(base.Digest())))
			},
			Entry("no swarm", JobCommand{CommandID: "c1"}),
			Entry("its path", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("n.yaml"), Budget: 5}}),
			Entry("its budget", JobCommand{CommandID: "c1", Swarm: &SwarmJobCommand{Path: swarmAbs("m.yaml"), Budget: 6}}),
		)
		It("is not taken for a body with an unknown field", func() {
			Expect(digestOf(`{"command_id":"c1","job_id":"j1"}`)).To(BeEmpty())
		})
	})

	Describe("ResolveJobCommand", func() {
		It("answers the prior job for the same command_id and digest", func() {
			got, _, err := ResolveJobCommand(context.Background(), "s1", jobCommand(), jobLogs())
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(jobLogs().jobs["s1"][0]))
		})
		It("flags such a repeat as one", func() {
			_, repeat, err := ResolveJobCommand(context.Background(), "s1", jobCommand(), jobLogs())
			Expect(err).NotTo(HaveOccurred())
			Expect(repeat).To(BeTrue())
		})
		It("refuses the same command_id with a different digest as command_conflict", func() {
			_, _, err := ResolveJobCommand(context.Background(), "s1", JobCommand{CommandID: "c1", Message: "changed"}, jobLogs())
			Expect(ErrorCode(err)).To(Equal(CodeCommandConflict))
		})
		DescribeTable("keeps the command_conflict message free of",
			func(secret string) {
				_, _, err := ResolveJobCommand(context.Background(), "s1", JobCommand{CommandID: "c1", Message: "changed"}, jobLogs())
				Expect(err.Error()).NotTo(ContainSubstring(secret))
			},
			Entry("the stored digest", digestOf(jobRequest)),
			Entry("the requested payload", "changed"),
		)
		DescribeTable("reports a new command",
			func(sessionID, commandID string) {
				_, repeat, err := ResolveJobCommand(context.Background(), sessionID, JobCommand{CommandID: commandID}, jobLogs())
				Expect(err).NotTo(HaveOccurred())
				Expect(repeat).To(BeFalse())
			},
			Entry("for a command_id the session has not accepted", "s1", "c2"),
			Entry("for a command_id only another session accepted", "s2", "c1"),
		)
		DescribeTable("fails with its own error instead of a new command",
			func(log JobLogReader, want string) {
				_, _, err := ResolveJobCommand(context.Background(), "s1", jobCommand(), log)
				Expect(err).To(MatchError(want))
			},
			Entry("for a nil reader", nil, "job log reader is nil"),
			Entry("for an unreadable log", &fakeJobLog{err: errors.New("log unreadable")}, "log unreadable"),
		)
	})

	Describe("LookupJob", func() {
		It("finds a job of the session by its ID", func() {
			want := Job{JobID: "j1", SessionID: "s1", CommandID: "c1", PayloadDigest: digestOf(jobRequest), State: JobCompleted, Cursor: 7}
			got := must(LookupJob(context.Background(), "s1", "j1", jobLogs()))
			Expect(got).To(Equal(want))
		})
		DescribeTable("answers job_not_found",
			func(log JobLogReader, jobID string) {
				_, err := LookupJob(context.Background(), "s1", jobID, log)
				Expect(ErrorCode(err)).To(Equal(CodeJobNotFound))
			},
			Entry("for a job of another session", jobLogs(), "j2"),
			Entry("for an unknown job ID", jobLogs(), "nope"),
			Entry("for a nil reader", nil, "j1"),
		)
		It("renders a foreign job and an unknown job as the same body", func() {
			_, foreign := LookupJob(context.Background(), "s1", "j2", jobLogs())
			_, unknown := LookupJob(context.Background(), "s1", "nope", jobLogs())
			Expect(ErrorCode(foreign) + foreign.Error()).To(Equal(ErrorCode(unknown) + unknown.Error()))
		})
		It("refuses an empty job ID as usage, never as absent", func() {
			_, err := LookupJob(context.Background(), "s1", "", jobLogs())
			Expect(ErrorCode(err)).To(Equal(CodeUsage))
		})
		It("returns the log read error instead of not found", func() {
			_, err := LookupJob(context.Background(), "s1", "j1", &fakeJobLog{err: errors.New("log unreadable")})
			Expect(err).To(MatchError("log unreadable"))
		})
	})

	Describe("the fixed refusals", func() {
		DescribeTable("keep out of the message",
			func(err error, detail string) { Expect(err.Error()).NotTo(ContainSubstring(detail)) },
			Entry("session_busy: the holder's host name", &SessionJobBusy{Holder: leaseHolder()}, "workbox"),
			Entry("session_busy: the holder's pid", &SessionJobBusy{Holder: leaseHolder()}, "4242"),
			Entry("session_busy: the unlock command", &SessionJobBusy{Holder: leaseHolder()}, "unlock"),
			Entry("job_cap_reached: the unlock remedy", ErrJobCapReached, "unlock"),
		)
		It("maps the session_busy refusal onto its code", func() {
			Expect(ErrorCode(&SessionJobBusy{Holder: leaseHolder()})).To(Equal(CodeSessionBusy))
		})
		It("maps it onto session_busy with no holder at all", func() {
			Expect(ErrorCode(&SessionJobBusy{})).To(Equal(CodeSessionBusy))
		})
	})
})
