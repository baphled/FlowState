package main

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Owning-package structure", func() {
	DescribeTable("checks production declarations", func(path, source string, errors int) {
		Expect(inspectSource(path, []byte(source))).To(HaveLen(errors))
	},
		Entry("new internal owner needs contract", "internal/runtime_extra/types.go", "package runtime_extra; type event struct{}", 1),
		Entry("nested known owner", "internal/runtime/nested/types.go", "package nested; type event struct{}", 0),
		Entry("transport adapter area is a registered owner", "internal/server/types.go", "package server; type event struct{}", 0),
		Entry("removed config area is not a registered owner", "internal/config/types.go", "package config; type event struct{}", 1),
		Entry("agent profile area is a registered owner", "internal/agent/types.go", "package agent; type profile struct{}", 0),
		Entry("skill area is a registered owner", "internal/skill/types.go", "package skill; type entry struct{}", 0),
		Entry("provider health area is a registered owner", "internal/providerhealth/types.go", "package providerhealth; type entry struct{}", 0),
		Entry("web console adapter area is a registered owner", "internal/webui/types.go", "package webui; type handler struct{}", 0),
		Entry("persistence adapter area is a registered owner", "internal/store/types.go", "package store; type event struct{}", 0),
		Entry("removed storage area is not a registered owner", "internal/storage/types.go", "package storage; type event struct{}", 1),
		Entry("unregistered public root", "pkg/engine/engine.go", "package engine;func work(){}", 1),
		Entry("type beside implementation", "scripts/fixture/service.go", "package service; type record struct{}", 1),
		Entry("type alias beside implementation", "scripts/fixture/service.go", "package service; type record = string", 1),
		Entry("owning type file", "scripts/fixture/types.go", "package service; type record struct{}", 0),
		Entry("specific type file", "scripts/fixture/event_types.go", "package service; type event struct{}", 0),
		Entry("methods elsewhere", "scripts/fixture/types.go", "package service; func run(){}", 1),
		Entry("mutable state elsewhere", "scripts/fixture/types.go", "package service; var state int", 1),
		Entry("related constants allowed", "scripts/fixture/types.go", "package service; const active=1", 0),
		Entry("fixture types exempt", "scripts/fixture/service_test.go", "package service; type fixture struct{}", 0),
		Entry("catch-all package forbidden", "scripts/fixture/types.go", "package common; type record struct{}", 1),
		Entry("malformed source", "scripts/fixture/types.go", "package", 1),
	)
})

var _ = Describe("Layer dependencies", func() {
	DescribeTable("checks every production file regardless of build constraints", func(path, name string, allowed bool) {
		Expect(allowedImport(path, name)).To(Equal(allowed))
	},
		Entry("CLI platform SDK forbidden", "cmd/flowstate/main_freebsd.go", "example.com/sdk", false),
		Entry("CLI standard library", "cmd/flowstate/main.go", "context", true),
		Entry("domain port", "internal/runtime/engine.go", modulePath+"internal/provider", true),
		Entry("domain cannot import storage", "internal/runtime/engine.go", modulePath+"internal/store", false),
		Entry("nested domain cannot import storage", "internal/runtime/child/service.go", modulePath+"internal/store", false),
		Entry("domain cannot import transport", "internal/session/session_windows.go", "net/http", false),
		Entry("domain cannot import SQL", "internal/session/types.go", "database/sql/driver", false),
		Entry("domain cannot import SDK", "internal/runtime/a.go", "example.com/sdk", false),
		Entry("domain uses standard library", "internal/runtime/a.go", "context", true),
		Entry("CLI uses application", "cmd/flowstate/main.go", modulePath+"internal/app", true),
		Entry("CLI cannot import concrete store", "cmd/flowstate/main.go", modulePath+"internal/store", false),
		Entry("adapter cannot import lifecycle", "internal/provider/zai/deep/a.go", modulePath+"internal/runtime/child", false),
		Entry("store adapter cannot import application", "internal/store/a.go", modulePath+"internal/app", false),
		Entry("store adapter cannot import runtime", "internal/store/a.go", modulePath+"internal/runtime", false),
		Entry("oauth adapter cannot import application", "internal/oauth/a.go", modulePath+"internal/app", false),
		Entry("store adapter cannot import command", "internal/store/a.go", modulePath+"cmd/flowstate", false),
		Entry("adapter imports port", "internal/provider/zai/a.go", modulePath+"internal/provider", true),
		Entry("internal never imports command", "internal/app/a.go", modulePath+"cmd/flowstate", false),
		Entry("CLI cannot import the removed config package", "cmd/flowstate/main.go", modulePath+"internal/config", false),
		Entry("CLI cannot import a nested config package", "cmd/flowstate/main.go", modulePath+"internal/config/loader", false),
		Entry("CLI imports server adapter", "cmd/flowstate/main.go", modulePath+"internal/server", true),
		Entry("CLI cannot import the web console adapter", "cmd/flowstate/main.go", modulePath+"internal/webui", false),
		Entry("CLI cannot serve HTTP", "cmd/flowstate/main.go", "net/http", false),
		Entry("CLI cannot import HTTP test subtree", "cmd/flowstate/main.go", "net/http/httptest", false),
		Entry("server adapter serves HTTP", "internal/server/a.go", "net/http", true),
		Entry("server adapter cannot import application", "internal/server/a.go", modulePath+"internal/app", false),
		Entry("server adapter cannot import command", "internal/server/a.go", modulePath+"cmd/flowstate", false),
		Entry("agent profile adapter cannot import application", "internal/agent/a.go", modulePath+"internal/app", false),
		Entry("agent profile adapter cannot import command", "internal/agent/a.go", modulePath+"cmd/flowstate", false),
		Entry("agent profile adapter may parse YAML", "internal/agent/a.go", "gopkg.in/yaml.v3", true),
		Entry("skill adapter cannot import application", "internal/skill/a.go", modulePath+"internal/app", false),
		Entry("skill adapter cannot import command", "internal/skill/a.go", modulePath+"cmd/flowstate", false),
		Entry("skill adapter may parse YAML", "internal/skill/a.go", "gopkg.in/yaml.v3", true),
		Entry("provider health adapter cannot import application", "internal/providerhealth/a.go", modulePath+"internal/app", false),
		Entry("provider health adapter cannot import command", "internal/providerhealth/a.go", modulePath+"cmd/flowstate", false),
		Entry("provider health adapter may use the system package", "internal/providerhealth/a.go", "golang.org/x/sys/windows", true),
		Entry("web console adapter cannot import application", "internal/webui/a.go", modulePath+"internal/app", false),
		Entry("web console adapter cannot import runtime", "internal/webui/a.go", modulePath+"internal/runtime", false),
		Entry("web console adapter cannot import command", "internal/webui/a.go", modulePath+"cmd/flowstate", false),
		Entry("web console adapter may import the server adapter", "internal/webui/a.go", modulePath+"internal/server", true),
		Entry("web console adapter serves HTTP", "internal/webui/a.go", "net/http", true),
		Entry("web console adapter embeds assets", "internal/webui/a.go", "embed", true),
	)
	It("rejects inline rule suppression", func() {
		Expect(inspectSource("scripts/fixture/service.go", []byte("package service\n//nolint:depguard\nfunc work(){}"))).To(HaveLen(1))
	})
})

// internal/webui is declared before its first production file exists (ADR-007 amendment of 2026-12-02;
// PLAN-WEB-001 W0b). The checker constrains import direction only: "standard library only" and "one
// http.Handler constructor" are review rules, so these entries pin which finding fires, never a stdlib-only claim.
var _ = Describe("Web console adapter registration", func() {
	DescribeTable("reports the declared internal/webui area end to end", func(path, source string, expected []string) {
		matchers := make([]any, 0, len(expected))
		for _, text := range expected {
			matchers = append(matchers, ContainSubstring(text))
		}
		Expect(inspectSource(path, []byte(source))).To(ConsistOf(matchers))
	},
		Entry("a production file raises no ownership finding", "internal/webui/webui.go", "package webui\n// Handler serves the web console.\nfunc Handler() {}", nil),
		Entry("an import of the application is an import finding", "internal/webui/webui.go", "package webui\nimport _ \""+modulePath+"internal/app\"", []string{"violates the owning-layer contract"}),
		Entry("an import of the server adapter raises no finding", "internal/webui/webui.go", "package webui\nimport _ \""+modulePath+"internal/server\"", nil),
		Entry("standard library imports raise no finding", "internal/webui/webui.go", "package webui\nimport (\n\t_ \"embed\"\n\t_ \"net/http\"\n)", nil),
		Entry("an unregistered internal area keeps the ownership finding", "internal/unknown/x.go", "package unknown", []string{"declare and review package ownership"}),
		Entry("cmd importing the web console is an import finding", "cmd/flowstate/serve.go", "package main\nimport _ \""+modulePath+"internal/webui\"", []string{"violates the owning-layer contract"}),
	)
})

var _ = Describe("Public source documentation", func() {
	DescribeTable("checks parsed exported declarations even behind build tags", func(path, source string, errors int) {
		Expect(inspectSource(path, []byte(source))).To(HaveLen(errors))
	},
		Entry("interface method docs required", "scripts/fixture/types.go", "package service\n// Worker handles bounded work.\ntype Worker interface { Run() }", 1),
		Entry("interface method documented", "scripts/fixture/types.go", "package service\n// Worker handles bounded work.\ntype Worker interface {\n// Run executes one item.\nRun()\n}", 0),
		Entry("function requires documentation", "scripts/fixture/service.go", "package service;func Open(){}", 1),
		Entry("function names its contract", "scripts/fixture/service.go", "package service\n// Open creates an isolated session.\nfunc Open(){}", 0),
		Entry("wrong comment name rejected", "scripts/fixture/service.go", "package service\n// Work creates a session.\nfunc Open(){}", 1),
		Entry("public type needs doc", "scripts/fixture/types.go", "package service;type Event struct{}", 1),
		Entry("public alias needs doc", "scripts/fixture/types.go", "package service;type Event = string", 1),
		Entry("public constant needs doc", "scripts/fixture/constants.go", "package service;const Active=1", 1),
		Entry("platform file docs checked", "scripts/fixture/service_windows.go", "//go:build windows\n\npackage service;func Open(){}", 1),
	)
})

var _ = Describe("Metric waivers", func() {
	It("rejects a cyclomatic-complexity waiver", func() {
		Expect(inspectSource("scripts/fixture/service.go", []byte("package service\n//gocyclo:ignore\nfunc work(){}"))).To(HaveLen(1))
	})
})
