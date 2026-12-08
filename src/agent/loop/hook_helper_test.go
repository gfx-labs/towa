package loop_test

import (
	"io"
	"os"
	"testing"
)

const loopHookFlag = "--towa-loop-hook"

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == loopHookFlag {
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = os.Stdout.WriteString(os.Args[2])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func loopHookCmd(answer string) []string {
	return []string{os.Args[0], loopHookFlag, answer}
}
