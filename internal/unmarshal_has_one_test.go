package internal

import (
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/chalk-ai/chalk-go/internal/tests/fixtures"
	assert "github.com/stretchr/testify/require"
)

type nestedHasOneDeepest struct {
	Id    *string
	Score *float64
}

type nestedHasOneLeaf struct {
	Id      *string
	Rate    *float64
	Deepest *nestedHasOneDeepest
}

type nestedHasOneMiddle struct {
	Id       *string
	PriceMax *float64
	Leaf     *nestedHasOneLeaf
}

type nestedHasOneRoot struct {
	Id     *string
	Middle *nestedHasOneMiddle
}

func unmarshalNestedHasOne(t *testing.T, columns map[string]any) []nestedHasOneRoot {
	t.Helper()
	record, err := ColumnMapToRecord(columns, fixtures.TestAllocator)
	assert.NoError(t, err)
	defer record.Release()
	table := array.NewTableFromRecords(record.Schema(), []arrow.RecordBatch{record})
	defer table.Release()

	var resultHolders []nestedHasOneRoot
	assert.NoError(t, UnmarshalTableInto(table, &resultHolders))
	return resultHolders
}

// A has-one two levels deep, alongside a scalar on the intermediate has-one.
// Previously the nested has-one was silently dropped (left nil).
func TestUnmarshalTableNestedHasOneWithSibling(t *testing.T) {
	t.Parallel()
	resultHolders := unmarshalNestedHasOne(t, map[string]any{
		"nested_has_one_root.id":               []string{"root_1"},
		"nested_has_one_root.middle.price_max": []float64{2500.0},
		"nested_has_one_root.middle.leaf.rate": []float64{0.42},
	})
	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, "root_1", *resultHolders[0].Id)
	assert.NotNil(t, resultHolders[0].Middle)
	assert.Equal(t, 2500.0, *resultHolders[0].Middle.PriceMax)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.Equal(t, 0.42, *resultHolders[0].Middle.Leaf.Rate)
}

// No column initializes the intermediate has-one first, so the nested
// codec must allocate every struct on the path with its own type.
func TestUnmarshalTableNestedHasOneWithoutSibling(t *testing.T) {
	t.Parallel()
	resultHolders := unmarshalNestedHasOne(t, map[string]any{
		"nested_has_one_root.id":               []string{"root_1", "root_2"},
		"nested_has_one_root.middle.leaf.rate": []float64{0.42, 0.84},
	})
	assert.Equal(t, 2, len(resultHolders))
	for i, expected := range []float64{0.42, 0.84} {
		assert.NotNil(t, resultHolders[i].Middle)
		assert.Nil(t, resultHolders[i].Middle.PriceMax)
		assert.NotNil(t, resultHolders[i].Middle.Leaf)
		assert.Equal(t, expected, *resultHolders[i].Middle.Leaf.Rate)
	}
}

func TestUnmarshalTableNestedHasOneThreeLevels(t *testing.T) {
	t.Parallel()
	resultHolders := unmarshalNestedHasOne(t, map[string]any{
		"nested_has_one_root.id":                        []string{"root_1"},
		"nested_has_one_root.middle.leaf.deepest.score": []float64{7.5},
	})
	assert.Equal(t, 1, len(resultHolders))
	assert.NotNil(t, resultHolders[0].Middle)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.NotNil(t, resultHolders[0].Middle.Leaf.Deepest)
	assert.Equal(t, 7.5, *resultHolders[0].Middle.Leaf.Deepest.Score)
}

// Forward compatibility still holds for nested has-ones: a nested has-one
// missing from the struct is skipped without erring.
func TestUnmarshalTableExtraFeaturesInNestedHasOne(t *testing.T) {
	t.Parallel()
	resultHolders := unmarshalNestedHasOne(t, map[string]any{
		"nested_has_one_root.id":                        []string{"root_1"},
		"nested_has_one_root.middle.leaf.rate":          []float64{0.42},
		"nested_has_one_root.middle.not_in_struct.rate": []float64{1.0},
	})
	assert.Equal(t, 1, len(resultHolders))
	assert.NotNil(t, resultHolders[0].Middle)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.Equal(t, 0.42, *resultHolders[0].Middle.Leaf.Rate)
}
