package cmder

import (
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	require.NoError(t, run(t, c, "do", "--name", "x"))
	assert.True(t, c.ran)
	assert.Equal(t, "x", c.name)
}

func TestCommandReportsAnError(t *testing.T) {
	failed := errors.New("boom")
	assert.ErrorIs(t, run(t, &testCmder{err: failed}, "do"), failed)
}

func TestCobraErrorsFailTheProcess(t *testing.T) {
	for _, args := range [][]string{{"do", "--nmae", "x"}, {"do", "extra"}, {"nope"}} {
		c := &testCmder{}
		name := strings.Join(args, " ")
		assert.Error(t, run(t, c, args...), name)
		assert.False(t, c.ran, "%s: the command does not run", name)
	}
}
