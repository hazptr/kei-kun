// Package engine reads the text in an image with the PP-OCRv6 models on GoMLX's Go backend (ADR
// 0028 §2): one model finds the lines, the other reads each.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"

	"github.com/gomlx/compute"
	// The "go" backend.
	_ "github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/graph"
	"github.com/gomlx/gomlx/core/tensors"
	"github.com/gomlx/gomlx/ml/model"
	onnx "github.com/gomlx/onnx-gomlx/onnx/parser"
)

const (
	// backendConfig: one worker, as the process has one CPU, and no probe of the memory's speed,
	// which allocates hundreds of MiB for a moment.
	backendConfig = "go:parallelism=1,no_probe"
	// maxLines is how many lines of an image are read, from the top.
	maxLines = 200
	// minConfidence is the least mean probability of a line's letters for it to count.
	minConfidence = 0.6
)

// Line is one line of text and how sure the model is of it, 0 to 1.
type Line struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
}

// Engine is the loaded models. One Read at a time.
type Engine struct {
	find, read *network
	letters    []string
}

// New loads the models of dir (models.sh) and compiles them for every shape Read uses, so that the
// first image takes no longer than the next.
func New(ctx context.Context, dir string) (*Engine, error) {
	backend, err := compute.NewWithConfig(backendConfig)
	if err != nil {
		return nil, fmt.Errorf("start backend: %w", err)
	}
	e := &Engine{}
	if e.find, err = load(backend, filepath.Join(dir, "det.onnx")); err != nil {
		return nil, err
	}
	if e.read, err = load(backend, filepath.Join(dir, "rec.onnx")); err != nil {
		return nil, err
	}
	conf, err := os.ReadFile(filepath.Join(dir, "rec.yml")) //nolint:gosec // the operator's directory
	if err != nil {
		return nil, fmt.Errorf("read letters: %w", err)
	}
	if e.letters, err = letters(string(conf)); err != nil {
		return nil, err
	}
	if err := e.compile(ctx); err != nil {
		return nil, err
	}
	return e, nil
}

// compile runs both models once in every shape.
func (e *Engine) compile(ctx context.Context) error {
	for _, short := range shortSides() {
		for _, s := range []image.Point{{X: short, Y: longSide}, {X: longSide, Y: short}} {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("compile: %w", err)
			}
			if _, _, err := e.find.run(make([]float32, 3*s.X*s.Y), s.X, s.Y); err != nil {
				return err
			}
		}
	}
	for _, w := range lineWidths() {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("compile: %w", err)
		}
		_, dims, err := e.read.run(make([]float32, 3*w*lineHeight), w, lineHeight)
		if err != nil {
			return err
		}
		if len(dims) != 3 || dims[2] != len(e.letters) {
			return fmt.Errorf("line model answers %v for %d letters", dims, len(e.letters))
		}
	}
	return nil
}

// Read returns the lines of m in reading order, those it is less than 0.6 sure of left out. It
// stops with ctx's error between lines.
func (e *Engine) Read(ctx context.Context, m *image.RGBA) ([]Line, error) {
	boxes, err := e.lines(m)
	if err != nil {
		return nil, err
	}
	found := make([]placed, 0, len(boxes))
	for _, b := range boxes[:min(len(boxes), maxLines)] {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("read lines: %w", err)
		}
		x, w := cut(m, b)
		p, dims, err := e.read.run(x, w, lineHeight)
		if err != nil {
			return nil, err
		}
		text, conf := decode(p, dims[2], e.letters)
		if text != "" && conf >= minConfidence {
			found = append(found, placed{Line{Text: text, Confidence: conf}, b})
		}
	}
	return inOrder(found), nil
}

// placed is a line read and where it stands.
type placed struct {
	line Line
	box  box
}

// inOrder returns the lines from top to bottom, those side by side from left to right.
func inOrder(found []placed) []Line {
	slices.SortStableFunc(found, func(a, b placed) int { return cmp.Compare(a.box.y, b.box.y) })
	out := make([]Line, 0, len(found))
	for len(found) > 0 {
		first := found[0].box
		n := 1
		for n < len(found) && found[n].box.y-first.y < min(first.h, found[n].box.h)/2 {
			n++
		}
		row := found[:n]
		slices.SortStableFunc(row, func(a, b placed) int { return cmp.Compare(a.box.x, b.box.x) })
		for _, p := range row {
			out = append(out, p.line)
		}
		found = found[n:]
	}
	return out
}

// network is one model, compiled once for each input shape it is run with.
type network struct {
	name string
	exec *model.Exec
}

func load(backend compute.Backend, path string) (*network, error) {
	name := filepath.Base(path)
	file, err := os.ReadFile(path) //nolint:gosec // the operator's directory
	if err != nil {
		return nil, fmt.Errorf("read model: %w", err)
	}
	m, err := onnx.Parse(file)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	store := model.NewStore()
	if err = m.VariablesToScope(store.RootScope()); err != nil {
		return nil, fmt.Errorf("weights of %s: %w", name, err)
	}
	inputs, _ := m.Inputs()
	if len(inputs) != 1 {
		return nil, fmt.Errorf("%s has %d inputs, want 1", name, len(inputs))
	}
	exec, err := model.NewExec(backend, store, func(s *model.Scope, x *graph.Node) *graph.Node {
		return m.CallGraph(s, x.Graph(), map[string]*graph.Node{inputs[0]: x})[0]
	})
	if err != nil {
		return nil, fmt.Errorf("prepare %s: %w", name, err)
	}
	return &network{name: name, exec: exec}, nil
}

// run is the model's first output, and its dimensions, for one image of w by h: x holds the three
// colours one after the other, each row by row.
func (n *network) run(x []float32, w, h int) (out []float32, dims []int, err error) {
	in := tensors.FromFlatDataAndDimensions(x, 1, 3, h, w)
	defer func() { err = errors.Join(err, in.FinalizeAll()) }()
	res, err := n.exec.Call(in)
	if err != nil {
		return nil, nil, fmt.Errorf("run %s: %w", n.name, err)
	}
	defer func() {
		for _, t := range res {
			err = errors.Join(err, t.FinalizeAll())
		}
	}()
	if len(res) == 0 {
		return nil, nil, fmt.Errorf("run %s: no output", n.name)
	}
	out, err = tensors.CopyFlatData[float32](res[0])
	if err != nil {
		return nil, nil, fmt.Errorf("output of %s: %w", n.name, err)
	}
	return out, slices.Clone(res[0].Shape().Dimensions), nil
}
