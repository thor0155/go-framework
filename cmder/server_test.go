package cmder

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/thor0155/go-framework/obj"
	"go.uber.org/zap"
)

type testCmder struct {
	err  error
	ran  bool
	name string
}

func (c *testCmder) Command() string                   { return "do" }
func (c *testCmder) Description() string               { return "a test command" }
func (c *testCmder) ProvideArgs() cobra.PositionalArgs { return cobra.NoArgs }
func (c *testCmder) FlagSet(f *pflag.FlagSet)          { f.StringVar(&c.name, "name", "", "") }
func (c *testCmder) Run(ctx CmderContext) {
	c.ran = true
	if c.err != nil {
		ctx.Error(c.err)
	}
}

// run starts a server without the loop on args and returns the error the
// lifecycle shuts down with.
func run(t *testing.T, c *testCmder, args ...string) error {
	t.Helper()
	emitter := obj.NewShutdownEmitter()
	s := NewCmderServer(&CmderConfig{}, Cmders{c}, zap.NewNop(), emitter)
	s.rootCmd.SetArgs(args)
	s.rootCmd.SilenceUsage, s.rootCmd.SilenceErrors = true, true
	s.Start()
	return emitter.Err()
}

func TestCommandSucceeds(t *testing.T) {
	c := &testCmder{}
	if err := run(t, c, "do", "--name", "x"); err != nil || !c.ran || c.name != "x" {
		t.Fatalf("err %v, ran %v, name %q", err, c.ran, c.name)
	}
}

func TestCommandReportsAnError(t *testing.T) {
	failed := errors.New("boom")
	if err := run(t, &testCmder{err: failed}, "do"); !errors.Is(err, failed) {
		t.Fatalf("err = %v, want %v", err, failed)
	}
}

func TestCobraErrorsFailTheProcess(t *testing.T) {
	for _, args := range [][]string{{"do", "--nmae", "x"}, {"do", "extra"}, {"nope"}} {
		c := &testCmder{}
		err := run(t, c, args...)
		if err == nil || c.ran {
			t.Fatalf("%s: err %v, ran %v", strings.Join(args, " "), err, c.ran)
		}
	}
}
