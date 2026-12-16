// The helper is invoked by the Portainer Docker client with networking disabled.
// Credentials stay in the private control volume, never in Docker arguments.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/portainer/portainer/api/traffic/protocol"
)

const settings = `config_version: 2
name: portainer
dataplaneapi:
  scheme: [unix]
  socket_path: /ctl/dpa.sock
  debug_socket_path: /ctl/debug.sock
  pid_file: /ctl/dpa.pid
  user:
  - name: controller
    insecure: true
    password: "%s"
  transaction:
    transaction_dir: /conf/tx
    backups_number: 3
    backups_dir: /conf/bck
  resources:
    maps_dir: /conf/maps
    general_storage_dir: /conf/general
    dataplane_storage_dir: /conf/storage
    spoe_dir: /conf/spoe
    spoe_transaction_dir: /conf/spoetx
    ssl_certs_dir: /conf/ssl
haproxy:
  config_file: /conf/haproxy.cfg
  haproxy_bin: /usr/sbin/haproxy
  master_worker_mode: true
  master_runtime: /bridge/master.sock
  reload:
    reload_delay: 1
    reload_strategy: custom
    reload_cmd: /bin/false
    restart_cmd: /bin/false
log_targets:
- log_to: stdout
  log_types: [app]
  log_level: warning
`

type job = protocol.Job
type result = protocol.Report

var client = &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", "/ctl/dpa.sock")
}}}

func call(path, body string) ([]byte, string, error) {
	key, err := os.ReadFile("/ctl/key")
	if err != nil {
		return nil, "", err
	}
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequest(method, "http://localhost/v3/services/haproxy/"+path, strings.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.SetBasicAuth("controller", string(key))
	req.Header.Set("Content-Type", "text/plain")
	res, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return nil, "", fmt.Errorf("DPA rejected request (%d)", res.StatusCode)
	}
	return data, res.Header.Get("Reload-ID"), err
}

func version() int {
	b, _, err := call("configuration/version", "")
	var n int
	if err != nil || json.Unmarshal(b, &n) != nil {
		return -1
	}
	return n
}

func running(marker string) bool {
	c, err := net.DialTimeout("unix", "/bridge/revision.sock", time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	fmt.Fprint(c, "GET / HTTP/1.0\r\n\r\n")
	b, err := io.ReadAll(io.LimitReader(c, 4096))
	return err == nil && strings.HasSuffix(string(b), "\r\n\r\n"+marker)
}

func matches(want string) bool {
	b, err := os.ReadFile("/conf/haproxy.cfg")
	if err != nil {
		return false
	}
	return canonical(string(b)) == canonical(want)
}

// DPA rewrites the order of sections and unrelated directives. Preserve
// ordering within each rule type, especially use_backend and http-request.
func canonical(cfg string) string {
	var section string
	var rows []string
	order := map[string]int{}
	for _, line := range strings.Split(cfg, "\n") {
		v := strings.TrimSpace(line)
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		if v == "defaults unnamed_defaults_1" {
			v = "defaults"
		}
		if v == line || v == "defaults" {
			section = v
			rows = append(rows, section)
			continue
		}
		directive, _, _ := strings.Cut(v, " ")
		if directive != "http-request" && directive != "use_backend" && directive != "tcp-request" {
			directive = v
		}
		k := section + "|" + directive
		order[k]++
		rows = append(rows, fmt.Sprintf("%s|%05d|%s", k, order[k], v))
	}
	slices.Sort(rows)
	return strings.Join(rows, "\n")
}

func health() map[string]protocol.Backend {
	c, err := net.DialTimeout("unix", "/bridge/stats.sock", time.Second)
	if err != nil {
		return nil
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	fmt.Fprint(c, "show stat\n")
	return readStats(io.LimitReader(c, 2<<20))
}

func readStats(src io.Reader) map[string]protocol.Backend {
	rows := csv.NewReader(src)
	rows.FieldsPerRecord = -1
	header, err := rows.Read()
	if err != nil {
		return nil
	}
	fields := map[string]int{}
	for i, key := range header {
		fields[key] = i
	}
	out := map[string]protocol.Backend{}
	listener := false
	for {
		row, err := rows.Read()
		if err == io.EOF {
			if !listener {
				return nil
			}
			return out
		}
		if err != nil {
			return nil
		}
		if len(row) < 2 {
			continue
		}
		get := func(k string) string {
			if i, ok := fields[k]; ok && i < len(row) {
				return row[i]
			}
			return ""
		}
		if row[0] == "ingress" && row[1] == "FRONTEND" && get("status") == "OPEN" {
			listener = true
		}
		if !strings.HasPrefix(row[0], "be_") {
			continue
		}
		num := func(k string) uint64 { v, _ := strconv.ParseUint(get(k), 10, 64); return v }
		b := out[row[0]]
		if row[1] == "BACKEND" {
			b.Sessions = num("scur")
			b.Total = num("stot")
			b.Errors = num("hrsp_5xx") + num("econ") + num("eresp")
		} else if strings.HasPrefix(row[1], "node") {
			st := get("status")
			if st == "UP" || strings.HasPrefix(st, "UP ") {
				b.Healthy++
			}
		}
		out[row[0]] = b
	}
}

func run(j job, r *result) error {
	if j.Action == "init" {
		for _, dir := range strings.Fields("tx bck maps general storage spoe spoetx ssl") {
			if e := os.MkdirAll("/conf/"+dir, 0700); e != nil {
				return e
			}
		}
		if _, err := os.Stat("/conf/haproxy.cfg"); !os.IsNotExist(err) {
			return fmt.Errorf("configuration exists")
		}
		// Install a tiny entrypoint for restarts initiated by Docker itself.
		// The control volume is private to this Data Plane API instance.
		self, err := os.ReadFile("/proc/self/exe")
		if err != nil {
			return err
		}
		if err := os.WriteFile("/ctl/start-dpa", self, 0700); err != nil {
			return err
		}
		var token [32]byte
		rand.Read(token[:])
		key := hex.EncodeToString(token[:])
		if err := os.WriteFile("/ctl/key", []byte(key), 0600); err != nil {
			return err
		}
		if err := os.WriteFile("/ctl/dp.yml", fmt.Appendf(nil, settings, key), 0600); err != nil {
			return err
		}
		return os.WriteFile("/conf/haproxy.cfg", []byte(j.Current), 0600)
	}
	for i := 0; i < 24; i++ {
		r.Version = version()
		if r.Version >= 0 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if r.Version < 0 {
		return fmt.Errorf("Data Plane API unavailable")
	}
	if j.Next != "" {
		if j.Version != r.Version || !matches(j.Current) {
			return fmt.Errorf("precondition: configuration drift detected")
		}
		path := fmt.Sprintf("configuration/raw?version=%d", j.Version)
		if _, _, err := call(path+"&only_validate=true", j.Next); err != nil {
			return fmt.Errorf("validate: %w", err)
		}
		_, rid, err := call(path, j.Next)
		if err != nil {
			return err
		}
		if rid == "" {
			return fmt.Errorf("missing reload ID")
		}
		r.Reload = rid
		for i := 0; ; i++ {
			if i >= 40 {
				return fmt.Errorf("reload confirmation timed out")
			}
			data, _, e := call("reloads/"+rid, "")
			var status struct{ Status string }
			if e == nil && json.Unmarshal(data, &status) == nil {
				if status.Status == "succeeded" {
					break
				}
				if status.Status == "failed" {
					return fmt.Errorf("reload failed")
				}
			}
			time.Sleep(250 * time.Millisecond)
		}
		j.Current = j.Next
		r.Version = version()
		if r.Version != j.Version+1 {
			return fmt.Errorf("unexpected version after reload")
		}
	}
	if !matches(j.Current) {
		return fmt.Errorf("configuration drift detected")
	}
	for i := 0; i < 15; i++ {
		if running(j.Marker) {
			r.Health = health()
			if r.Health != nil {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("worker revision unconfirmed")
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "start-dpa" {
		// DPA leaves these Unix sockets behind after some shutdowns.
		for _, socket := range []string{"/ctl/dpa.sock", "/ctl/debug.sock"} {
			if err := os.Remove(socket); err != nil && !os.IsNotExist(err) {
				os.Exit(1)
			}
		}
		binary := "/usr/sbin/dataplaneapi"
		if syscall.Exec(binary, []string{binary, "-f", "/ctl/dp.yml"}, os.Environ()) != nil {
			os.Exit(1)
		}
		return
	}
	var j job
	var r result
	if json.NewDecoder(bytes.NewBufferString(os.Getenv("TRAFFIC_JOB"))).Decode(&j) != nil {
		os.Exit(2)
	}
	if err := run(j, &r); err != nil {
		r.Problem = err.Error()
	}
	json.NewEncoder(os.Stdout).Encode(r)
}
