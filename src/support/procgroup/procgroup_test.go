package procgroup_test

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/support/procgroup"
)

const envRole = "TOWA_PROCGROUP_TEST_ROLE"

func TestMain(m *testing.M) {
	switch os.Getenv(envRole) {
	case "":
		os.Exit(m.Run())
	case "parent":
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), envRole+"=grandchild")
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(cmd.Process.Pid)
		ostest.SleepForever()
	case "grandchild":
		ostest.SleepForever()
	}
}

func TestKillStopsParentAndDescendant(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), envRole+"=parent")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = os.Stderr

	group, err := procgroup.Start(cmd)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = group.Kill()
		_ = cmd.Wait()
		_ = group.Close()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	childPID, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ostest.Kill(childPID) })
	require.True(t, ostest.Alive(childPID))

	require.NoError(t, group.Kill())
	_ = cmd.Wait()
	require.NoError(t, group.Close())

	require.Eventually(t, func() bool { return !ostest.Alive(childPID) }, 10*time.Second, 10*time.Millisecond)
}
