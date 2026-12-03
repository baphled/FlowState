package lintconfig_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestLintConfig(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Lint Config Suite") }
