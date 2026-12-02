package providerhealth

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestProviderHealth(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Provider health Suite")
}
