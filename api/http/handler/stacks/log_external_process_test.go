package stacks

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise the actual /bin/sh probe with a synthetic procfs, never signalling
// a real process or requiring Docker on the unit-test host.
func TestExternalVectorShell(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux collector")
	}
	dir := t.TempDir()
	path := func(file string) string { return filepath.Join(dir, file) }
	write := func(file, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path(file), []byte(body), 0700))
	}
	write("vector", "#!/bin/sh\necho 'vector 0.63.0'\n")
	require.NoError(t, os.Mkdir(path("data"), 0700))
	for _, pid := range []string{"1", "17"} {
		d := "proc/" + pid
		require.NoError(t, os.MkdirAll(path(d), 0700))
		write(d+"/stat", pid+" (vector) S "+strings.Repeat("0 ", 18)+"123456")
		write(d+"/status", "Uid:\t0 0 0 0\nSigCgt:\t0000000000004447\n")
		write(d+"/cmdline", "vector\x00--config\x00/config/managed.json\x00")
		write(d+"/environ", "")
	}
	// Even if PID 1 has an identical command line only the matching binary
	// is eligible to receive a signal.
	write("proc/1/exe", "agent")
	require.NoError(t, os.Symlink(path("vector"), path("proc/17/exe")))
	script := strings.NewReplacer("/proc/", "./proc/", "/var/lib/vector/", "./data/", "kill ", "record_signal ").Replace(externalVectorScript)
	script = "record_signal() { echo \"$*\" >> signals; }\n" + script
	run := func(mode string, want int) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-ec", script, "sh", mode)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir + ":/bin:/usr/bin"}
		out, _ := cmd.CombinedOutput()
		require.Equal(t, want, cmd.ProcessState.ExitCode(), "%s", out)
	}

	run("check", 0)
	run("current", 44)
	require.NoFileExists(t, path("data/portainer-process"))
	write("proc/17/cmdline", "vector\x00-c\x00/etc/vector/base.yaml\x00--config=/config/managed.json\x00--threads\x001\x00--allow-empty-config\x00")
	run("reload", 0)
	run("current", 0)
	write("proc/17/stat", "17 (vector) S "+strings.Repeat("0 ", 18)+"999999")
	run("current", 44)
	for _, args := range []string{
		"--config\x00/config/other.json",
		"--config\x00/config/managed.json\x00--config\x00/config",
		"--config\x00/config/managed.json\x00-c\x00/etc/..",
		"--config\x00/config/managed.json\x00-c\x00/etc/.",
		"--config\x00/config/managed.json\x00--watch-config",
		"--config\x00/config/managed.json\x00--config-dir\x00/config",
		"--config\x00/config/managed.json\x00-c\x00/config/managed.json",
		"--config\x00/config/managed.json\x00-c\x00/etc/vector/*.yaml",
		"--config\x00/config/managed.json\x00-c\x00/tmp/../config/custom.json",
		"--config\x00/etc/vector/base.yaml\n--config\n/config/managed.json",
		"validate\x00--config=/config/managed.json",
	} {
		write("proc/17/cmdline", "vector\x00"+args+"\x00")
		run("reload", 42)
	}
	write("proc/17/cmdline", "vector\x00-c\x00/config/managed.json\x00")
	for _, env := range []string{
		"A=1\x00VECTOR_WATCH_CONFIG=true\x00",
		"VECTOR_WATCH_CONFIG=TRUE\x00",
		"VECTOR_WATCH_CONFIG=on\x00",
		"VECTOR_CONFIG=/etc/vector/extra.yaml\x00",
	} {
		write("proc/17/environ", env)
		run("reload", 42)
	}
	write("proc/17/environ", "")
	write("proc/17/status", "Uid:\t0 1000 0 0\nSigCgt:\t0000000000004447\n")
	run("reload", 47)
	write("proc/17/status", "Uid:\t0 0 0 0\nSigCgt:\t0000000000004446\n")
	run("reload", 43)
	require.NoError(t, os.Remove(path("proc/1/exe")))
	require.NoError(t, os.Symlink(path("vector"), path("proc/1/exe")))
	run("reload", 41)
	require.NoError(t, os.Remove(path("proc/17/exe")))
	run("reload", 0)
	signals, err := os.ReadFile(path("signals"))
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(signals), "-HUP 17\n"))
	require.Equal(t, 1, strings.Count(string(signals), "-HUP 1\n"))
}

func TestExternalVectorProcessExec(t *testing.T) {
	for _, mode := range []string{"check", "current", "reload", "ambiguous", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			cli := elasticTestDocker(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/containers/agent/exec"):
					var opts container.ExecOptions
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&opts))
					assert.False(t, opts.Privileged || opts.AttachStdout || opts.AttachStderr || opts.AttachStdin)
					action := mode
					if action == "ambiguous" || action == "unverified" {
						action = "check"
					}
					assert.Equal(t, []string{"/bin/sh", "-ec", externalVectorScript, "sh", action}, opts.Cmd)
					_, _ = io.WriteString(w, `{"Id":"probe"}`)
				case strings.HasSuffix(r.URL.Path, "/exec/probe/start"):
					var opts container.ExecStartOptions
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&opts))
					assert.True(t, opts.Detach)
				case strings.HasSuffix(r.URL.Path, "/exec/probe/json"):
					status := container.ExecInspect{ExecID: "probe", ContainerID: "agent"}
					switch mode {
					case "ambiguous":
						status.ExitCode = 41
					case "unverified":
						status.ExecID = "wrong-exec"
					}
					_ = json.NewEncoder(w).Encode(status)
				default:
					t.Errorf("unexpected Docker API call %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			if mode == "current" {
				require.NoError(t, externalVectorCurrent(t.Context(), cli, "agent"))
				return
			}
			err := externalVectorProcess(t.Context(), cli, "agent", mode == "reload")
			switch mode {
			case "ambiguous":
				require.ErrorContains(t, err, "exactly one")
			case "unverified":
				require.ErrorContains(t, err, "Docker exec")
			default:
				require.NoError(t, err)
			}
		})
	}
}
