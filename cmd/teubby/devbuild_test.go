package main

import (
	"os/exec"
	"testing"
)

// teubby-dev is compiled only with -tags dev, so `go build ./...` never sees it:
// vet it here so it keeps compiling as the packages it uses change.
func TestDevCommandCompiles(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	if out, err := exec.Command(gobin, "vet", "-tags", "dev", "teubby/cmd/teubby-dev").CombinedOutput(); err != nil {
		t.Fatalf("go vet -tags dev ./cmd/teubby-dev: %v\n%s", err, out)
	}
}
