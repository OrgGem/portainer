package logexport

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/segmentio/encoding/json"
)

type Condition struct{ Source, Operator, Value string }

type Filter struct {
	Mode       string
	Conditions []Condition
}

var (
	ErrFiltered     = errors.New("event excluded by log rule")
	ErrFilterEngine = errors.New("Vector filter unavailable")
)

func (d Definition) ValidateFilter() error {
	f := d.Filter
	if f == nil {
		return nil
	}
	if d.Parser != "json" && d.Parser != "postgres" && d.Parser != "access" && d.Parser != "text" {
		return fmt.Errorf("%w: filters require structured input", ErrInvalid)
	}
	if (f.Mode != "AND" && f.Mode != "OR") || len(f.Conditions) < 1 || len(f.Conditions) > 8 {
		return fmt.Errorf("%w: choose AND or OR and 1 to 8 conditions", ErrInvalid)
	}
	for i, c := range f.Conditions {
		if !strings.HasPrefix(c.Source, "app.") || !validSource(c.Source) || sensitive.MatchString(c.Source) || c.Value == "" || len(c.Value) > 256 || strings.ContainsAny(c.Value, "\x00\r\n") || assignment.MatchString(c.Value) {
			return fmt.Errorf("%w: check application field and value in condition %d", ErrInvalid, i+1)
		}
		switch c.Operator {
		case "equals", "contains":
		case "regex":
			if _, err := regexp.Compile(c.Value); err != nil {
				return fmt.Errorf("%w: invalid regular expression in condition %d", ErrInvalid, i+1)
			}
		default:
			return fmt.Errorf("%w: unknown filter operator", ErrInvalid)
		}
	}
	return nil
}

func lookup(app map[string]any, source string) any {
	var value any = app
	for key := range strings.SplitSeq(strings.TrimPrefix(source, "app."), ".") {
		obj, _ := value.(map[string]any)
		value = obj[key]
	}
	return value
}

// Check exercises regex compilation in the installed Vector version even when
// the source is idle. Missing inputs never match and are fine for this probe.
func (e *FilterEngine) Check(d Definition) error {
	if d.Filter == nil {
		return nil
	}
	if err := d.ValidateFilter(); err != nil {
		return err
	}
	err := e.match(d.Filter, nil)
	if errors.Is(err, ErrFiltered) {
		return nil
	}
	return err
}

//go:embed filter.vrl
var filterProgram string

// A persistent, isolated evaluator accepts data, never user-provided code.
// All live rules share one evaluator. A historical job gets its own so a large
// replay cannot monopolize the live stream. No destination credentials here.
type FilterEngine struct {
	ctx     context.Context
	binary  string
	mu      sync.Mutex
	process *filterProcess
	seq     int64
}

type filterProcess struct {
	in      io.WriteCloser
	outFile *os.File
	out     *bufio.Reader
	cancel  context.CancelFunc
}

func (p *filterProcess) close() {
	if p == nil {
		return
	}
	p.cancel()
	if p.in != nil {
		_ = p.in.Close()
	}
	if p.outFile != nil {
		_ = p.outFile.Close()
	}
}

func NewFilterEngine(ctx context.Context, binary string) *FilterEngine {
	return &FilterEngine{ctx: ctx, binary: binary}
}

func (e *FilterEngine) start() (*filterProcess, error) {
	if !filepath.IsAbs(e.binary) || e.ctx.Err() != nil {
		return nil, ErrFilterEngine
	}
	dir, err := os.MkdirTemp("", "portainer-filter-")
	if err != nil {
		return nil, ErrFilterEngine
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(dir)
		}
	}()
	// Only the standalone evaluator reads an untyped array from stdin.
	// The managed collector builds its own local tests array.
	const input = "tests = array!(.tests)\n"
	config := map[string]any{
		"data_dir":   dir,
		"sources":    map[string]any{"input": map[string]any{"type": "stdin", "decoding": map[string]string{"codec": "json"}, "max_length": 4 << 20}},
		"transforms": map[string]any{"decide": map[string]any{"type": "remap", "inputs": []string{"input"}, "source": input + filterProgram, "drop_on_error": true, "drop_on_abort": true}},
		"sinks":      map[string]any{"decisions": map[string]any{"type": "console", "inputs": []string{"decide"}, "target": "stdout", "encoding": map[string]string{"codec": "json"}}},
	}
	body, err := json.Marshal(config)
	path := filesystem.JoinPaths(dir, "filters.json")
	if err != nil || os.WriteFile(path, body, 0600) != nil {
		return nil, ErrFilterEngine
	}
	ctx, cancel := context.WithCancel(e.ctx)
	cmd := exec.CommandContext(ctx, e.binary, "--config", path, "--threads", "1")
	cmd.Env = []string{"HOME=" + dir, "VECTOR_LOG=error"}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, ErrFilterEngine
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		cancel()
		_ = in.Close()
		return nil, ErrFilterEngine
	}
	cmd.Stdout = pw
	if cmd.Start() != nil {
		cancel()
		_ = in.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, ErrFilterEngine
	}
	_ = pw.Close()
	started = true
	go func() {
		_ = cmd.Wait()
		cancel()
		_ = os.RemoveAll(dir)
	}()
	return &filterProcess{in, pr, bufio.NewReaderSize(pr, 1024), cancel}, nil
}

type operand struct {
	Input any    `json:"input"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

func (e *FilterEngine) match(f *Filter, app map[string]any) error {
	if e == nil {
		return ErrFilterEngine
	}
	if len(f.Conditions) < 1 || len(f.Conditions) > 8 {
		return ErrInvalid
	}
	tests := make([]operand, 0, len(f.Conditions))
	size := 0
	for _, c := range f.Conditions {
		v := scalar(lookup(app, c.Source), "string")
		if s, ok := v.(string); ok {
			size += len(s)
		}
		if size > 512<<10 {
			return ErrLimit
		}
		tests = append(tests, operand{v, c.Operator, c.Value})
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ctx.Err() != nil {
		return ErrFilterEngine
	}
	e.seq++
	data, err := json.Marshal(map[string]any{"id": e.seq, "mode": f.Mode, "tests": tests})
	if err != nil || len(data) >= 4<<20-1 {
		return ErrLimit
	}
	if e.process == nil {
		e.process, err = e.start()
		if err != nil {
			return err
		}
	}
	p := e.process
	timer := time.AfterFunc(3*time.Second, p.cancel)
	var result struct {
		ID    int64 `json:"id"`
		Valid bool  `json:"valid"`
		Keep  *bool `json:"keep"`
	}
	var line []byte
	if _, err = p.in.Write(append(data, '\n')); err == nil {
		line, err = p.out.ReadSlice('\n')
	}
	timedOut := !timer.Stop()
	// Discard the process after any protocol failure. Never consume a previous
	// event's decision or fall back to exporting an unchecked row.
	if err != nil || json.Unmarshal(line, &result) != nil || result.ID != e.seq || result.Keep == nil {
		p.close()
		e.process = nil
		return ErrFilterEngine
	}
	if timedOut {
		p.close()
		e.process = nil
	}
	if !result.Valid {
		return fmt.Errorf("%w: Vector rejected a filter expression", ErrInvalid)
	}
	if !*result.Keep {
		return ErrFiltered
	}
	return nil
}
