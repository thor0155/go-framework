package slicetool

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMap(t *testing.T) {
	assert.Equal(t, []string{"3", "1", "3"}, Map([]int{3, 1, 3}, strconv.Itoa))
}

func TestMapOfNilIsAnEmptyList(t *testing.T) {
	b, err := json.Marshal(Map(nil, strconv.Itoa))
	require.NoError(t, err)
	assert.Equal(t, "[]", string(b))
}
