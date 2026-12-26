// Package exampletest shows a view in a runnable example, which has no testing.T to give nsgotest.
package exampletest

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Show starts app in a desktop window, for an example to press and read. end closes it, as the end of a test does.
func Show(app func(cx *core.Scope) core.Node) (window *nsgotest.App, end func()) {
	t := &example{}
	return nsgotest.Start(t, app, nsgotest.Size(1000, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"})), t.end
}

// example is the test an example stands for. A failure panics, since an example can end no other way before its output is compared, and so does what it leaves to the nil TB.
type example struct {
	testing.TB
	cleanups []func()
}

func (*example) Helper()                      {}
func (*example) Failed() bool                 { return false }
func (*example) Log(args ...any)              { fmt.Fprintln(os.Stderr, args...) }
func (*example) Logf(f string, args ...any)   { fmt.Fprintf(os.Stderr, f+"\n", args...) }
func (*example) Error(args ...any)            { panic(fmt.Sprint(args...)) }
func (*example) Errorf(f string, args ...any) { panic(fmt.Sprintf(f, args...)) }
func (*example) Fatal(args ...any)            { panic(fmt.Sprint(args...)) }
func (*example) Fatalf(f string, args ...any) { panic(fmt.Sprintf(f, args...)) }
func (e *example) Cleanup(f func())           { e.cleanups = append(e.cleanups, f) }

// TempDir is where the app keeps its files, until the end.
func (e *example) TempDir() string {
	dir, err := os.MkdirTemp("", "example-")
	if err != nil {
		panic(err)
	}
	e.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func (e *example) end() {
	for _, f := range slices.Backward(e.cleanups) {
		f()
	}
}
