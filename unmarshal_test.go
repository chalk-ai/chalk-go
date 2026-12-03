package chalk

import (
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	commonv1 "github.com/chalk-ai/chalk-go/gen/chalk/common/v1"
	"github.com/chalk-ai/chalk-go/internal"
	"github.com/chalk-ai/chalk-go/internal/tests/fixtures"
	"github.com/chalk-ai/chalk-go/pkg/errors"
	assert "github.com/stretchr/testify/require"
)

type unmarshalTransaction struct {
	Id                    *string
	AmountP30D            *int64 `name:"amount_p30d"`
	FeatureWithLongName1  *string
	FeatureWithLongName2  *string
	FeatureWithLongName3  *string
	FeatureWithLongName4  *string
	FeatureWithLongName5  *string
	FeatureWithLongName6  *string
	FeatureWithLongName7  *string
	FeatureWithLongName8  *string
	FeatureWithLongName9  *string
	FeatureWithLongName10 *string
	FeatureWithLongName11 *string
	FeatureWithLongName12 *string
	FeatureWithLongName13 *string
}

type unmarshalLatLNG struct {
	Lat *float64 `dataclass_field:"true"`
	Lng *float64 `dataclass_field:"true"`
}

type unmarshalUSER struct {
	Id *string

	Int *int64

	// Versioned features
	Grade   *int `versioned:"default(2)"`
	GradeV1 *int `versioned:"true"`
	GradeV2 *int `versioned:"true"`

	// Windowed features
	AvgSpend map[string]*float64 `windows:"1m,5m,1h"`

	// Dataclass features
	LatLng *unmarshalLatLNG

	// Has-many features
	Txns *[]unmarshalTransaction
}

type user struct {
	// TODO: This has to be "user" and not any other name,
	//       otherwise unmarshalling returns a validation error.
	//       But we really shouldn't need this struct to be
	//       named "user" in order to unmarshal features in the
	//       namespace "user".
	Id              *int64
	FavoriteNumbers *[]int64
	FavoriteColors  *[]string
}

func TestOnlineQueryUnmarshalNonBulkAllTypes(t *testing.T) {
	t.Parallel()

	// Mimic JSON deser which returns all numbers as `float64`
	data := []FeatureResult{
		{
			Field: "all_types.int",
			Value: float64(123),
		},
		{
			Field: "all_types.float",
			Value: float64(123),
		},
		{
			Field: "all_types.string",
			Value: "abc",
		},
		{
			Field: "all_types.bool",
			Value: true,
		},
		{
			Field: "all_types.timestamp",
			Value: "2024-05-09T22:29:00Z",
		},
		{
			Field: "all_types.int_list",
			Value: []any{float64(1), float64(2), float64(3)},
		},
		{
			Field: "all_types.nested_int_pointer_list",
			Value: []any{[]any{float64(1), float64(2)}, []any{float64(3), float64(4)}},
		},
		{
			Field: "all_types.nested_int_list",
			Value: []any{[]any{float64(1), float64(2)}, []any{float64(3), float64(4)}},
		},
		{
			Field: "all_types.windowed_int__60__",
			Value: 1,
		},
		{
			Field: "all_types.windowed_int__300__",
			Value: 2,
		},
		{
			Field: "all_types.windowed_int__3600__",
			Value: 3,
		},
		{
			Field: "all_types.dataclass",
			Value: []any{float64(1.0), float64(2.0)},
		},
		{
			Field: "all_types.dataclass_list",
			Value: []any{[]any{float64(1.0), float64(2.0)}, []any{float64(3.0), float64(4.0)}},
		},
		{
			Field: "all_types.nested.id",
			Value: "nested_id",
		},
		{
			Field: "all_types.has_many",
			Value: map[string]any{
				"columns": []any{
					"id",
					"int",
					"float",
					"string",
					"bool",
					"timestamp",
					"int_list",
					"nested_int_pointer_list",
					"nested_int_list",
					"windowed_int__60__",
					"windowed_int__300__",
					"windowed_int__3600__",
					"dataclass",
					"dataclass_list",
				},
				"values": []any{
					// id column
					[]any{
						"id1",
						"id2",
					},
					// int column
					[]any{
						float64(123),
						float64(456),
					},
					// float column
					[]any{
						float64(123),
						float64(456),
					},
					// string column
					[]any{
						"abc",
						"def",
					},
					// bool column
					[]any{
						true,
						false,
					},
					// timestamp column
					[]any{
						"2024-05-09T22:29:00Z",
						"2024-05-09T22:30:00Z",
					},
					// int_list column
					[]any{
						[]any{float64(1), float64(2), float64(3)},
						[]any{float64(4), float64(5), float64(6)},
					},
					// nested_int_pointer_list column
					[]any{
						[]any{
							[]any{float64(1), float64(2)},
						},
						[]any{
							[]any{float64(3), float64(4)},
						},
					},
					// nested_int_list column
					[]any{
						[]any{
							[]any{float64(1), float64(2)},
						},
						[]any{
							[]any{float64(3), float64(4)},
						},
					},
					// windowed_int__60__ column
					[]any{
						float64(1),
						float64(2),
					},
					// windowed_int__300__ column
					[]any{
						float64(3),
						float64(4),
					},
					// windowed_int__3600__ column
					[]any{
						float64(5),
						float64(6),
					},
					// dataclass column
					[]any{
						[]any{float64(1.0), float64(2.0)},
						[]any{float64(3.0), float64(4.0)},
					},
					// dataclass_list column
					[]any{
						[]any{
							[]any{float64(1.0), float64(2.0)},
						},
						[]any{
							[]any{float64(3.0), float64(4.0)},
						},
					},
				},
			},
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	features := fixtures.AllTypes{}
	unmarshalErr := result.UnmarshalInto(&features)
	if unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	assert.Nil(t, unmarshalErr)
	assert.Equal(t, int64(123), *features.Int)
	assert.Equal(t, float64(123), *features.Float)
	assert.Equal(t, "abc", *features.String)
	assert.Equal(t, true, *features.Bool)
	assert.Equal(t, time.Date(2024, 5, 9, 22, 29, 0, 0, time.UTC), *features.Timestamp)
	assert.Equal(t, []int64{1, 2, 3}, *features.IntList)
	assert.Equal(t, 2, len(*features.NestedIntPointerList))
	assert.Equal(t, []int64{1, 2}, *(*features.NestedIntPointerList)[0])
	assert.Equal(t, []int64{3, 4}, *(*features.NestedIntPointerList)[1])
	assert.Equal(t, 2, len(*features.NestedIntList))
	assert.Equal(t, []int64{1, 2}, (*features.NestedIntList)[0])
	assert.Equal(t, []int64{3, 4}, (*features.NestedIntList)[1])
	assert.Equal(t, int64(1), *features.WindowedInt["1m"])
	assert.Equal(t, int64(2), *features.WindowedInt["5m"])
	assert.Equal(t, int64(3), *features.WindowedInt["1h"])
	assert.Equal(t, float64(1.0), *features.Dataclass.Lat)
	assert.Equal(t, float64(2.0), *features.Dataclass.Lng)
	assert.Equal(t, 2, len(*features.DataclassList))
	assert.Equal(t, float64(1.0), *(*features.DataclassList)[0].Lat)
	assert.Equal(t, float64(2.0), *(*features.DataclassList)[0].Lng)
	assert.Equal(t, float64(3.0), *(*features.DataclassList)[1].Lat)
	assert.Equal(t, float64(4.0), *(*features.DataclassList)[1].Lng)
	assert.Equal(t, "nested_id", *features.Nested.Id)
	assert.Nil(t, features.Nested.ShouldAlwaysBeNil)
	assert.Nil(t, features.Nested.Nested)

	// Has-manys
	assert.Equal(t, 2, len(*features.HasMany))
	assert.Equal(t, "id1", *(*features.HasMany)[0].Id)
	assert.Equal(t, "id2", *(*features.HasMany)[1].Id)
	assert.Equal(t, int64(123), *(*features.HasMany)[0].Int)
	assert.Equal(t, int64(456), *(*features.HasMany)[1].Int)
	assert.Equal(t, float64(123), *(*features.HasMany)[0].Float)
	assert.Equal(t, float64(456), *(*features.HasMany)[1].Float)
	assert.Equal(t, "abc", *(*features.HasMany)[0].String)
	assert.Equal(t, "def", *(*features.HasMany)[1].String)
	assert.Equal(t, true, *(*features.HasMany)[0].Bool)
	assert.Equal(t, false, *(*features.HasMany)[1].Bool)
	assert.Equal(t, time.Date(2024, 5, 9, 22, 29, 0, 0, time.UTC), *(*features.HasMany)[0].Timestamp)
	assert.Equal(t, time.Date(2024, 5, 9, 22, 30, 0, 0, time.UTC), *(*features.HasMany)[1].Timestamp)
	assert.Equal(t, []int64{1, 2, 3}, *(*features.HasMany)[0].IntList)
	assert.Equal(t, []int64{4, 5, 6}, *(*features.HasMany)[1].IntList)
	assert.Equal(t, 1, len(*(*features.HasMany)[0].NestedIntPointerList))
	assert.Equal(t, 1, len(*(*features.HasMany)[1].NestedIntPointerList))
	assert.Equal(t, []int64{1, 2}, *(*(*features.HasMany)[0].NestedIntPointerList)[0])
	assert.Equal(t, []int64{3, 4}, *(*(*features.HasMany)[1].NestedIntPointerList)[0])
	assert.Equal(t, 1, len(*(*features.HasMany)[0].NestedIntList))
	assert.Equal(t, 1, len(*(*features.HasMany)[1].NestedIntList))
	assert.Equal(t, []int64{1, 2}, (*(*features.HasMany)[0].NestedIntList)[0])
	assert.Equal(t, []int64{3, 4}, (*(*features.HasMany)[1].NestedIntList)[0])
	assert.Equal(t, int64(1), *(*features.HasMany)[0].WindowedInt["1m"])
	assert.Equal(t, int64(2), *(*features.HasMany)[1].WindowedInt["1m"])
	assert.Equal(t, int64(3), *(*features.HasMany)[0].WindowedInt["5m"])
	assert.Equal(t, int64(4), *(*features.HasMany)[1].WindowedInt["5m"])
	assert.Equal(t, int64(5), *(*features.HasMany)[0].WindowedInt["1h"])
	assert.Equal(t, int64(6), *(*features.HasMany)[1].WindowedInt["1h"])
	assert.Equal(t, float64(1.0), *(*features.HasMany)[0].Dataclass.Lat)
	assert.Equal(t, float64(2.0), *(*features.HasMany)[0].Dataclass.Lng)
	assert.Equal(t, float64(3.0), *(*features.HasMany)[1].Dataclass.Lat)
	assert.Equal(t, float64(4.0), *(*features.HasMany)[1].Dataclass.Lng)
	assert.Equal(t, 1, len(*(*features.HasMany)[0].DataclassList))
	assert.Equal(t, float64(1.0), *(*(*features.HasMany)[0].DataclassList)[0].Lat)
	assert.Equal(t, float64(2.0), *(*(*features.HasMany)[0].DataclassList)[0].Lng)
	assert.Equal(t, 1, len(*(*features.HasMany)[1].DataclassList))
	assert.Equal(t, float64(3.0), *(*(*features.HasMany)[1].DataclassList)[0].Lat)
	assert.Equal(t, float64(4.0), *(*(*features.HasMany)[1].DataclassList)[0].Lng)
}

func TestUnmarshalVersionedFeatures(t *testing.T) {
	t.Parallel()
	data := []FeatureResult{
		{
			Field:     "unmarshal_user.grade",
			Value:     1,
			Pkey:      "khjdsfjhdksjfh",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
		{
			Field:     "unmarshal_user.grade@2",
			Value:     2,
			Pkey:      "kjhsdfkjkdjfk",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	user := unmarshalUSER{}
	unmarshalErr := result.UnmarshalInto(&user)
	if unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	assert.Nil(t, unmarshalErr)
	assert.Equal(t, 2, *user.Grade)
	assert.Equal(t, 1, *user.GradeV1)
	assert.Equal(t, 2, *user.GradeV2)
}

func TestUnmarshalWindowedFeatures(t *testing.T) {
	t.Parallel()
	data := []FeatureResult{
		{
			Field:     "unmarshal_user.avg_spend__60__",
			Value:     60.0,
			Pkey:      "khjdsfjhdksjfh",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
		{
			Field:     "unmarshal_user.avg_spend__300__",
			Value:     300.0,
			Pkey:      "kjhsdfkjkdjfk",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
		{
			Field:     "unmarshal_user.avg_spend__3600__",
			Value:     3600.0,
			Pkey:      "kjhsdfkjkdjfk",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	user := unmarshalUSER{}
	unmarshalErr := result.UnmarshalInto(&user)
	if unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	assert.Nil(t, unmarshalErr)
	assert.Equal(t, 60.0, *user.AvgSpend["1m"])
	assert.Equal(t, 300.0, *user.AvgSpend["5m"])
	assert.Equal(t, 3600.0, *user.AvgSpend["1h"])
}

func TestUnmarshalWindowedFeaturesChildrenAllNil(t *testing.T) {
	t.Parallel()
	data := []FeatureResult{
		{
			Field:     "unmarshal_user.avg_spend__60__",
			Value:     nil,
			Pkey:      "khjdsfjhdksjfh",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
		{
			Field:     "unmarshal_user.avg_spend__300__",
			Value:     nil,
			Pkey:      "kjhsdfkjkdjfk",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
		{
			Field:     "unmarshal_user.avg_spend__3600__",
			Value:     nil,
			Pkey:      "kjhsdfkjkdjfk",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	user := unmarshalUSER{}
	unmarshalErr := result.UnmarshalInto(&user)
	if unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	assert.Nil(t, unmarshalErr)
	assert.NotNil(t, user.AvgSpend) // We intentionally want this to not be nil
	val, ok := user.AvgSpend["1m"]
	assert.True(t, ok)
	assert.Nil(t, val)
	val, ok = user.AvgSpend["5m"]
	assert.True(t, ok)
	assert.Nil(t, val)
	val, ok = user.AvgSpend["1h"]
	assert.True(t, ok)
	assert.Nil(t, val)
}

func TestUnmarshalWindowedFeaturesChildrenAllNilBulk(t *testing.T) {
	type Account struct {
		Id            *string
		UnmarshalUser unmarshalUSER
	}
	type Root struct {
		Account       Account
		UnmarshalUser unmarshalUSER
	}

	bulkData := make(map[string]any)
	bulkData["unmarshal_user.id"] = []string{"abc"}
	bulkData["unmarshal_user.avg_spend__60__"] = []*float64{nil}
	bulkData["unmarshal_user.avg_spend__300__"] = []*float64{nil}
	bulkData["unmarshal_user.avg_spend__3600__"] = []*float64{nil}
	bulkData["account.unmarshal_user.id"] = []string{"abc"}
	bulkData["account.unmarshal_user.avg_spend__60__"] = []*float64{nil}

	record, err := internal.ColumnMapToRecord(bulkData, fixtures.TestAllocator)
	assert.NoError(t, err)

	table := array.NewTableFromRecords(record.Schema(), []arrow.RecordBatch{record})
	res := OnlineQueryBulkResult{
		ScalarsTable: table,
	}

	rootStructs := make([]Root, 1)
	assert.NoError(t, internal.PopulateNamespaceMemos(reflect.TypeFor[[]Root](), nil))
	assert.NoError(t, res.UnmarshalInto(&rootStructs))

	assert.Equal(t, 1, len(rootStructs))
	assert.Equal(t, "abc", *rootStructs[0].UnmarshalUser.Id)
	assert.NotNil(t, rootStructs[0].UnmarshalUser.AvgSpend)
	val, ok := rootStructs[0].UnmarshalUser.AvgSpend["1m"]
	assert.True(t, ok)
	assert.Nil(t, val)
	val, ok = rootStructs[0].UnmarshalUser.AvgSpend["5m"]
	assert.True(t, ok)
	assert.Nil(t, val)
	val, ok = rootStructs[0].UnmarshalUser.AvgSpend["1h"]
	assert.True(t, ok)
	assert.Nil(t, val)

	assert.Equal(t, "abc", *rootStructs[0].Account.UnmarshalUser.Id)
	assert.NotNil(t, rootStructs[0].Account.UnmarshalUser.AvgSpend)
	val, ok = rootStructs[0].Account.UnmarshalUser.AvgSpend["1m"]
	assert.True(t, ok)
	assert.Nil(t, val)
}

func TestUnmarshalDataclassFeatures(t *testing.T) {
	t.Parallel()
	data := []FeatureResult{
		{
			Field:     "unmarshal_user.lat_lng",
			Value:     []any{1.0, 2.0},
			Pkey:      "khjdsfjhdksjfh",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	user := unmarshalUSER{}
	unmarshalErr := result.UnmarshalInto(&user)
	if unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	assert.Nil(t, unmarshalErr)
	assert.Equal(t, 1.0, *user.LatLng.Lat)
	assert.Equal(t, 2.0, *user.LatLng.Lng)
}

func TestUnmarshalWrongType(t *testing.T) {
	t.Parallel()
	fqn := "unmarshal_user.int"
	data := []FeatureResult{
		{
			Field:     fqn,
			Value:     "1",
			Pkey:      "abc",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}
	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}
	user := unmarshalUSER{}
	unmarshalErr := result.UnmarshalInto(&user)
	if unmarshalErr == nil {
		fmt.Println("We successfully unmarshalled the wrong type into a struct field - the value is: ", *user.Int)
		t.Fatal("Expected an error when unmarshalling the wrong type into a struct field")
	} else {
		assert.Contains(t, unmarshalErr.Error(), fqn)
		assert.Contains(t, unmarshalErr.Error(), internal.KindMismatchError(reflect.Int64, reflect.String).Error())
		fmt.Println("We correctly surfaced an unmarshal type mismatch error - the error is: ", unmarshalErr)
	}
}

func TestUnmarshalHasManyWithNoValues(t *testing.T) {
	t.Parallel()
	data := []FeatureResult{
		{
			Field:     "all_types.has_many",
			Value:     map[string]any{"columns": []any{}, "values": []any{}},
			Pkey:      "abc",
			Timestamp: nil,
			Meta:      nil,
			Error:     nil,
		},
	}

	result := OnlineQueryResult{
		Data:     data,
		Meta:     nil,
		features: nil,
	}

	features := fixtures.AllTypes{}
	unmarshalErr := result.UnmarshalInto(&features)
	if unmarshalErr == nil {
		t.Fatal("Expected an error when unmarshalling has-many with no values")
	} else {
		assert.ErrorIs(t, unmarshalErr, errors.ErrEmptyHasManyValues)
	}

}

// Test primitives unmarshalling only.
func TestUnmarshalOnlineQueryBulkResultPrimitives(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.String: []string{"abc", "def"},
		fixtureRoot.AllTypes.Float:  []float64{1.0, 2.0},
		fixtureRoot.AllTypes.Bool:   []bool{true, false},
		fixtureRoot.AllTypes.Int:    []int{1, 2},
		fixtureRoot.AllTypes.Timestamp: []time.Time{
			time.Date(2024, 5, 9, 22, 29, 0, 0, time.UTC),
			time.Date(2024, 5, 9, 22, 30, 0, 0, time.UTC),
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.NoError(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{ScalarsTable: scalarsTable}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))
	assert.Equal(t, "abc", *resultHolders[0].String)
	assert.Equal(t, "def", *resultHolders[1].String)
	assert.Equal(t, 1.0, *resultHolders[0].Float)
	assert.Equal(t, 2.0, *resultHolders[1].Float)
	assert.Equal(t, true, *resultHolders[0].Bool)
	assert.Equal(t, false, *resultHolders[1].Bool)
	assert.Equal(t, int64(1), *resultHolders[0].Int)
	assert.Equal(t, int64(2), *resultHolders[1].Int)
	assert.Equal(t, time.Date(2024, 5, 9, 22, 29, 0, 0, time.UTC), *resultHolders[0].Timestamp)
	assert.Equal(t, time.Date(2024, 5, 9, 22, 30, 0, 0, time.UTC), *resultHolders[1].Timestamp)
}

// TestUnmarshalOnlineQueryBulkResultDataclasses tests unmarshalling
// a bulk query result with dataclass features. This test first
// builds an Arrow table that contains a column of dataclass features,
// then unmarshals the table into appropriate structs.
func TestUnmarshalOnlineQueryBulkResultDataclasses(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	lat := 37.7749
	lng := 122.4194
	lat2 := 47.6062
	lng2 := 122.3321
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.Dataclass: []*fixtures.LatLng{
			{
				Lat: &lat,
				Lng: &lng,
			},
			nil,
			{
				Lat: &lat2,
				Lng: &lng2,
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 3, len(resultHolders))
	assert.Equal(t, fixtures.LatLng{Lat: &lat, Lng: &lng}, *resultHolders[0].Dataclass)
	assert.Nil(t, resultHolders[1].Dataclass)
	assert.Equal(t, fixtures.LatLng{Lat: &lat2, Lng: &lng2}, *resultHolders[2].Dataclass)
}

// TestUnmarshalQueryBulkOptionalDataclassNested
func TestUnmarshalQueryBulkOptionalDataclassNested(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassWithDataclass: []*fixtures.Child{
			{
				Name: new("Alice"),
				Mom: &fixtures.Parent{
					Name: new("Alice's Mom"),
					Dad: &fixtures.Grandparent{
						Name: new("Alice's Grandpa"),
					},
				},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, "Alice", *resultHolders[0].DataclassWithDataclass.Name)
	assert.Equal(t, "Alice's Mom", *resultHolders[0].DataclassWithDataclass.Mom.Name)
	assert.Equal(t, "Alice's Grandpa", *resultHolders[0].DataclassWithDataclass.Mom.Dad.Name)
	assert.Nil(t, resultHolders[0].DataclassWithDataclass.Dad)
	assert.Nil(t, resultHolders[0].DataclassWithDataclass.Mom.Mom)
}

func TestUnmarshalBulkQueryDataclassWithOverrides(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	name := "abc"
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassWithOverrides: []fixtures.DclassWithOverrides{
			{
				CamelName: &name,
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, "abc", *resultHolders[0].DataclassWithOverrides.CamelName)
}

func TestUnmarshalBulkQueryDataclassList(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	lat1a := 37.7749
	lng1a := 122.4194
	lat1b := 47.6062
	lng1b := 122.3321
	lat2a := 43.6532
	lng2a := 79.3832
	lat2b := 40.7128
	lng2b := 74.0060

	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassList: [][]fixtures.LatLng{
			{
				{
					Lat: &lat1a,
					Lng: &lng1a,
				},
				{
					Lat: &lat1b,
					Lng: &lng1b,
				},
			},
			{
				{
					Lat: &lat2a,
					Lng: &lng2a,
				},
				{
					Lat: &lat2b,
					Lng: &lng2b,
				},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))
	assert.Equal(t, 2, len(*resultHolders[0].DataclassList))
	assert.Equal(t, fixtures.LatLng{Lat: &lat1a, Lng: &lng1a}, (*resultHolders[0].DataclassList)[0])
	assert.Equal(t, fixtures.LatLng{Lat: &lat1b, Lng: &lng1b}, (*resultHolders[0].DataclassList)[1])
	assert.Equal(t, 2, len(*resultHolders[1].DataclassList))
	assert.Equal(t, fixtures.LatLng{Lat: &lat2a, Lng: &lng2a}, (*resultHolders[1].DataclassList)[0])
	assert.Equal(t, fixtures.LatLng{Lat: &lat2b, Lng: &lng2b}, (*resultHolders[1].DataclassList)[1])
}

func TestUnmarshalBulkQueryNestedIntListWithInnerNilSlice(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.NestedIntList: [][][]int64{
			{
				{1, 2},
				nil,
				{3, 4},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, 3, len(*resultHolders[0].NestedIntList))
	assert.Equal(t, []int64{1, 2}, (*resultHolders[0].NestedIntList)[0])
	assert.Equal(t, len((*resultHolders[0].NestedIntList)[1]), 0)
	assert.Equal(t, []int64{3, 4}, (*resultHolders[0].NestedIntList)[2])
}

func TestUnmarshalBulkQueryNestedIntPointerList(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.NestedIntPointerList: []*[]*[]int64{
			{
				{1, 2},
				{3, 4},
			},
			{
				{5, 6},
				{7, 8},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))
	assert.Equal(t, 2, len(*resultHolders[0].NestedIntPointerList))
	assert.Equal(t, []int64{1, 2}, *(*resultHolders[0].NestedIntPointerList)[0])
	assert.Equal(t, []int64{3, 4}, *(*resultHolders[0].NestedIntPointerList)[1])
	assert.Equal(t, 2, len(*resultHolders[1].NestedIntPointerList))
	assert.Equal(t, []int64{5, 6}, *(*resultHolders[1].NestedIntPointerList)[0])
	assert.Equal(t, []int64{7, 8}, *(*resultHolders[1].NestedIntPointerList)[1])
}

func TestUnmarshalBulkQueryNestedIntPointerListWithFirstLevelNil(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.NestedIntPointerList: []*[]*[]int64{
			{
				{1, 2},
				{3, 4},
			},
			nil,
			{
				{5, 6},
				{7, 8},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 3, len(resultHolders))
	assert.Equal(t, 2, len(*resultHolders[0].NestedIntPointerList))
	assert.Equal(t, []int64{1, 2}, *((*resultHolders[0].NestedIntPointerList)[0]))
	assert.Equal(t, []int64{3, 4}, *((*resultHolders[0].NestedIntPointerList)[1]))
	assert.Nil(t, resultHolders[1].NestedIntPointerList)
	assert.Equal(t, 2, len(*resultHolders[2].NestedIntPointerList))
	assert.Equal(t, []int64{5, 6}, *((*resultHolders[2].NestedIntPointerList)[0]))
	assert.Equal(t, []int64{7, 8}, *((*resultHolders[2].NestedIntPointerList)[1]))
}

func TestUnmarshalBulkQueryNestedPointerListWithInnerLevelNil(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.NestedIntPointerList: []*[]*[]int64{
			{
				{1, 2},
				nil,
				{3, 4},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, 3, len(*resultHolders[0].NestedIntPointerList))
	assert.Equal(t, []int64{1, 2}, *(*resultHolders[0].NestedIntPointerList)[0])
	assert.Nil(t, (*resultHolders[0].NestedIntPointerList)[1])
	assert.Equal(t, []int64{3, 4}, *(*resultHolders[0].NestedIntPointerList)[2])
}

func TestUnmarshalBulkQueryDataclassWithList(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassWithList: []*fixtures.FavoriteThings{
			{
				Numbers: &[]int64{1, 2},
				Words:   &[]string{"abc", "def"},
			},
			{
				Numbers: &[]int64{3, 4},
				Words:   &[]string{"ghi", "jkl"},
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))
	assert.Equal(t, 2, len(*resultHolders[0].DataclassWithList.Numbers))
	assert.Equal(t, int64(1), (*resultHolders[0].DataclassWithList.Numbers)[0])
	assert.Equal(t, int64(2), (*resultHolders[0].DataclassWithList.Numbers)[1])
	assert.Equal(t, 2, len(*resultHolders[0].DataclassWithList.Words))
	assert.Equal(t, "abc", (*resultHolders[0].DataclassWithList.Words)[0])
	assert.Equal(t, "def", (*resultHolders[0].DataclassWithList.Words)[1])

	assert.Equal(t, 2, len(*resultHolders[1].DataclassWithList.Numbers))
	assert.Equal(t, int64(3), (*resultHolders[1].DataclassWithList.Numbers)[0])
	assert.Equal(t, int64(4), (*resultHolders[1].DataclassWithList.Numbers)[1])
	assert.Equal(t, 2, len(*resultHolders[1].DataclassWithList.Words))
	assert.Equal(t, "ghi", (*resultHolders[1].DataclassWithList.Words)[0])
	assert.Equal(t, "jkl", (*resultHolders[1].DataclassWithList.Words)[1])
}

func TestUnmarshalBulkQueryDataclassWithNils(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassWithNils: []fixtures.Possessions{
			{
				Car:   new("Toyota"),
				Yacht: nil,
				Plane: new("Boeing"),
			},
			{
				Car:   new("Honda"),
				Yacht: new("Yamaha"),
				Plane: nil,
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))
	assert.Equal(t, "Toyota", *resultHolders[0].DataclassWithNils.Car)
	assert.Nil(t, resultHolders[0].DataclassWithNils.Yacht)
	assert.Equal(t, "Boeing", *resultHolders[0].DataclassWithNils.Plane)

	assert.Equal(t, "Honda", *resultHolders[1].DataclassWithNils.Car)
	assert.Equal(t, "Yamaha", *resultHolders[1].DataclassWithNils.Yacht)
	assert.Nil(t, resultHolders[1].DataclassWithNils.Plane)
}

// TestUnmarshalBulkQueryOptionalValues tests that when a
// feature is optional, we can still unmarshal a bulk query
// result successfully.
func TestUnmarshalBulkQueryOptionalValues(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "all_types.string", Type: arrow.BinaryTypes.LargeString},
	}, nil)
	recordBuilder := array.NewRecordBuilder(
		memory.NewGoAllocator(),
		schema,
	)
	defer recordBuilder.Release()
	recordBuilder.Field(0).(*array.LargeStringBuilder).AppendValues(
		[]string{"abc", "def", "ghi"},
		[]bool{true, false, true},
	)
	table := array.NewTableFromRecords(schema, []arrow.RecordBatch{recordBuilder.NewRecordBatch()})

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: table,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)
	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 3, len(resultHolders))
	assert.Equal(t, "abc", *resultHolders[0].String)
	assert.Nil(t, resultHolders[1].String)
	assert.Equal(t, "ghi", *resultHolders[2].String)
}

// TestUnmarshalBulkQueryTimestampsWithUnitVariety tests that when features
// are timestamps, we correctly use the time unit to unmarshal the timestamps.
func TestUnmarshalBulkQueryTimestampsWithUnitVariety(t *testing.T) {
	type timestampTypes struct {
		TimestampS  *time.Time
		TimestampMs *time.Time
		TimestampUs *time.Time
		TimestampNs *time.Time
	}

	for _, fixture := range []struct {
		unit           arrow.TimeUnit
		expectedTime   time.Time
		timestampValue int64
	}{
		{
			unit:           arrow.Microsecond,
			expectedTime:   time.Date(2024, 5, 9, 22, 29, 0, 111222000, time.UTC),
			timestampValue: time.Date(2024, 5, 9, 22, 29, 0, 111222333, time.UTC).UnixMicro(),
		},
		{
			unit:           arrow.Millisecond,
			expectedTime:   time.Date(2024, 5, 9, 22, 29, 0, 111000000, time.UTC),
			timestampValue: time.Date(2024, 5, 9, 22, 29, 0, 111222333, time.UTC).UnixMilli(),
		},
		{
			unit:           arrow.Second,
			expectedTime:   time.Date(2024, 5, 9, 22, 29, 0, 0, time.UTC),
			timestampValue: time.Date(2024, 5, 9, 22, 29, 0, 111222333, time.UTC).Unix(),
		},
		{
			unit:           arrow.Nanosecond,
			expectedTime:   time.Date(2024, 5, 9, 22, 29, 0, 111222333, time.UTC),
			timestampValue: time.Date(2024, 5, 9, 22, 29, 0, 111222333, time.UTC).UnixNano(),
		},
	} {
		t.Run(fmt.Sprintf("unit=%s", fixture.unit), func(t *testing.T) {
			schema := arrow.NewSchema([]arrow.Field{
				{Name: fmt.Sprintf("timestamp_types.timestamp_%s", fixture.unit.String()), Type: &arrow.TimestampType{
					Unit:     fixture.unit,
					TimeZone: "UTC",
				}},
			}, nil)
			recordBuilder := array.NewRecordBuilder(
				memory.NewGoAllocator(),
				schema,
			)
			defer recordBuilder.Release()
			recordBuilder.Field(0).(*array.TimestampBuilder).AppendValues(
				[]arrow.Timestamp{
					arrow.Timestamp(fixture.timestampValue),
				}, nil,
			)
			table := array.NewTableFromRecords(schema, []arrow.RecordBatch{recordBuilder.NewRecordBatch()})

			bulkRes := OnlineQueryBulkResult{
				ScalarsTable: table,
			}
			defer bulkRes.Release()

			resultHolders := make([]timestampTypes, 0)
			if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
				t.Fatal(err)
			}

			var actualTime *time.Time
			switch fixture.unit {
			case arrow.Second:
				actualTime = resultHolders[0].TimestampS
			case arrow.Millisecond:
				actualTime = resultHolders[0].TimestampMs
			case arrow.Microsecond:
				actualTime = resultHolders[0].TimestampUs
			case arrow.Nanosecond:
				actualTime = resultHolders[0].TimestampNs
			default:
				t.Fatalf("unexpected time unit: %s", fixture.unit)
			}

			assert.Equal(t, 1, len(resultHolders))
			assert.Equal(t, fixture.expectedTime, *actualTime)
		})
	}
}

// TestUnmarshalQueryBulkListOfPrimitives tests unmarshalling a column whose
// data type is a list of primitives.
func TestUnmarshalQueryBulkListOfPrimitives(t *testing.T) {
	// Not using `buildTableFromFeatureToValuesMap` like the scalar
	// primitives test above because `buildTableFromFeatureToValuesMap`
	// does not yet support converting a 2D list of primitives to an Arrow
	// array.
	// TODO: We can now use `buildTableFromFeatureToValuesMap` for this test.
	//       Migrate.
	encoded, readErr := os.ReadFile(filepath.Join(".", "internal", "sample_data", "list_of_primitives.txt"))
	if readErr != nil {
		log.Fatal(readErr)
	}

	bytesData, decodeErr := base64.StdEncoding.DecodeString(string(encoded))
	if decodeErr != nil {
		log.Fatal(decodeErr)
	}

	bulkResponse := OnlineQueryBulkResponse{}
	assert.Nil(t, bulkResponse.Unmarshal(bytesData))
	singleResponse := bulkResponse.QueryResults["0"]
	assert.Equal(t, len(singleResponse.Errors), 0)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: singleResponse.ScalarData,
		GroupsTables: singleResponse.GroupsData,
		Meta:         singleResponse.Meta,
	}
	defer bulkRes.Release()
	resultHolders := make([]user, 0)
	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}

	assert.Equal(t, 2, len(resultHolders))

	assert.Equal(t, 3, len(*resultHolders[0].FavoriteNumbers))
	assert.Equal(t, int64(1), (*resultHolders[0].FavoriteNumbers)[0])
	assert.Equal(t, int64(2), (*resultHolders[0].FavoriteNumbers)[1])
	assert.Equal(t, int64(3), (*resultHolders[0].FavoriteNumbers)[2])

	assert.Equal(t, 3, len(*resultHolders[1].FavoriteColors))
	assert.Equal(t, "red", (*resultHolders[1].FavoriteColors)[0])
	assert.Equal(t, "green", (*resultHolders[1].FavoriteColors)[1])
	assert.Equal(t, "blue", (*resultHolders[1].FavoriteColors)[2])
}

func TestSingleUnmarshalIntoExtraFields(t *testing.T) {
	t.Parallel()
	// For forward compatibility, i.e. when clients add
	// more fields to their dataclasses in chalkpy, we want
	// to default to not erring when trying to deserialize
	// a new field that does not yet exist in the Go struct.
	for _, fixture := range []struct {
		name      string
		data      []FeatureResult
		shouldErr bool
	}{
		{
			name: "single unmarshal list into dataclass struct",
			data: []FeatureResult{
				{
					Field: "all_types.dataclass",
					Value: []any{1.0, 2.0, 3.0},
				},
			},
			// Should error because silently ignoring extra fields here leads
			// to a correctness error.
			shouldErr: true,
		},
		{
			name: "single unmarshal struct into dataclass struct",
			data: []FeatureResult{
				{
					Field: "all_types.dataclass",
					Value: map[string]any{
						"lat":         1.0,
						"lng":         2.0,
						"extra_field": 3.0,
					},
				},
			},
		},
		{
			name: "single unmarshal feature class into feature struct",
			data: []FeatureResult{
				{
					Field: "all_types.extra_feature",
					Value: float64(1.0),
				},
			},
		},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			result := OnlineQueryResult{
				Data:     fixture.data,
				Meta:     nil,
				features: nil,
			}
			featureStruct := fixtures.AllTypes{}
			unmarshalErr := result.UnmarshalInto(&featureStruct)
			if fixture.shouldErr {
				assert.NotNil(t, unmarshalErr)
			} else {
				assert.Nil(t, unmarshalErr)
			}
		})
	}
}

func TestBulkUnmarshalExtraFields(t *testing.T) {
	// For forward compatibility, i.e. when users add
	// more fields to their dataclasses in chalkpy, we want
	// to default to not erring when trying to deserialize
	// a new field that does not yet exist in the Go struct.
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	lat := 37.7749
	lng := 122.4194
	extra := "extra"
	scalarsMap := map[any]any{
		fixtureRoot.AllTypes.DataclassWithExtraField: []*fixtures.LatLngWithExtraField{
			{
				Lat:   &lat,
				Lng:   &lng,
				Extra: &extra,
			},
		},
	}
	scalarsTable, scalarsErr := buildTableFromFeatureToValuesMap(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, lat, *resultHolders[0].DataclassWithExtraField.Lat)
	assert.Equal(t, lng, *resultHolders[0].DataclassWithExtraField.Lng)
}

func TestBulkUnmarshalExtraFeatures(t *testing.T) {
	// For forward compatibility, i.e. when users add
	// more features to their feature classes in chalkpy, we want
	// to default to not erring when trying to deserialize
	// a new field that does not yet exist in the Go struct.
	t.Parallel()
	scalarsMap := map[string]any{
		"all_types.extra_feature": []float64{1.0, 2.0},
	}
	scalarsTable, scalarsErr := tableFromFqnToValues(scalarsMap)
	assert.Nil(t, scalarsErr)

	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()

	resultHolders := make([]fixtures.AllTypes, 0)

	if err := bulkRes.UnmarshalInto(&resultHolders); err != nil {
		t.Fatal(err)
	}
}

func TestBulkUnmarshalExtraFeaturesInHasOne(t *testing.T) {
	// For forward compatibility, i.e. when users add
	// more features to their has-ones in chalkpy, we want
	// to default to not erring when trying to deserialize
	// a new field that does not yet exist in the Go struct.
	t.Parallel()

	scalarsMap := map[string]any{
		"all_types.int":                []int64{int64(12345)}, // This field exists
		"all_types.nested.id":          []string{"nested_id"}, // This field exists
		"all_types.nested.extra_field": []string{"extra"},     // This field does not exist
	}
	scalarsTable, err := tableFromFqnToValues(scalarsMap)
	assert.Nil(t, err)
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()
	var resultHolders []fixtures.AllTypes
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, int64(12345), *resultHolders[0].Int)
	assert.Equal(t, "nested_id", *resultHolders[0].Nested.Id)
}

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

func TestBulkUnmarshalNestedHasOneWithSibling(t *testing.T) {
	// A has-one two levels deep, alongside a scalar on the intermediate has-one.
	// Previously the nested has-one was silently dropped (left nil).
	t.Parallel()
	scalarsTable, err := tableFromFqnToValues(map[string]any{
		"nested_has_one_root.id":               []string{"root_1"},
		"nested_has_one_root.middle.price_max": []float64{2500.0},
		"nested_has_one_root.middle.leaf.rate": []float64{0.42},
	})
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{ScalarsTable: scalarsTable}
	defer bulkRes.Release()

	var resultHolders []nestedHasOneRoot
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, "root_1", *resultHolders[0].Id)
	assert.NotNil(t, resultHolders[0].Middle)
	assert.Equal(t, 2500.0, *resultHolders[0].Middle.PriceMax)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.Equal(t, 0.42, *resultHolders[0].Middle.Leaf.Rate)
}

func TestBulkUnmarshalNestedHasOneWithoutSibling(t *testing.T) {
	// No column initializes the intermediate has-one first, so the nested
	// codec must allocate every struct on the path with its own type.
	t.Parallel()
	scalarsTable, err := tableFromFqnToValues(map[string]any{
		"nested_has_one_root.id":               []string{"root_1", "root_2"},
		"nested_has_one_root.middle.leaf.rate": []float64{0.42, 0.84},
	})
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{ScalarsTable: scalarsTable}
	defer bulkRes.Release()

	var resultHolders []nestedHasOneRoot
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 2, len(resultHolders))
	for i, expected := range []float64{0.42, 0.84} {
		assert.NotNil(t, resultHolders[i].Middle)
		assert.Nil(t, resultHolders[i].Middle.PriceMax)
		assert.NotNil(t, resultHolders[i].Middle.Leaf)
		assert.Equal(t, expected, *resultHolders[i].Middle.Leaf.Rate)
	}
}

func TestBulkUnmarshalNestedHasOneThreeLevels(t *testing.T) {
	t.Parallel()
	scalarsTable, err := tableFromFqnToValues(map[string]any{
		"nested_has_one_root.id":                        []string{"root_1"},
		"nested_has_one_root.middle.leaf.deepest.score": []float64{7.5},
	})
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{ScalarsTable: scalarsTable}
	defer bulkRes.Release()

	var resultHolders []nestedHasOneRoot
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 1, len(resultHolders))
	assert.NotNil(t, resultHolders[0].Middle)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.NotNil(t, resultHolders[0].Middle.Leaf.Deepest)
	assert.Equal(t, 7.5, *resultHolders[0].Middle.Leaf.Deepest.Score)
}

func TestBulkUnmarshalExtraFeaturesInNestedHasOne(t *testing.T) {
	// Forward compatibility still holds for nested has-ones: an unknown
	// nested has-one is skipped without erring.
	t.Parallel()
	scalarsTable, err := tableFromFqnToValues(map[string]any{
		"nested_has_one_root.id":                        []string{"root_1"},
		"nested_has_one_root.middle.leaf.rate":          []float64{0.42},
		"nested_has_one_root.middle.not_in_struct.rate": []float64{1.0},
	})
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{ScalarsTable: scalarsTable}
	defer bulkRes.Release()

	var resultHolders []nestedHasOneRoot
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 1, len(resultHolders))
	assert.NotNil(t, resultHolders[0].Middle)
	assert.NotNil(t, resultHolders[0].Middle.Leaf)
	assert.Equal(t, 0.42, *resultHolders[0].Middle.Leaf.Rate)
}

func TestUnmarshalNestedHasOne(t *testing.T) {
	t.Parallel()
	result := OnlineQueryResult{
		Data: []FeatureResult{
			{Field: "nested_has_one_root.id", Value: "root_1"},
			{Field: "nested_has_one_root.middle.leaf.rate", Value: 0.42},
		},
	}
	var root nestedHasOneRoot
	assert.NoError(t, result.UnmarshalInto(&root))
	assert.NotNil(t, root.Middle)
	assert.NotNil(t, root.Middle.Leaf)
	assert.Equal(t, 0.42, *root.Middle.Leaf.Rate)
}

func TestBulkUnmarshalExtraFieldsInHasMany(t *testing.T) {
	// For forward compatibility, i.e. when users add
	// more features to their has-manys in chalkpy, we want
	// to default to not erring when trying to deserialize
	// a new field that does not yet exist in the Go struct.
	t.Parallel()

	scalarsMap := map[string]any{
		"all_types.int": []int64{int64(12345)}, // This field exists
		"all_types.has_many": [][]fixtures.LevelOneNest{
			{
				fixtures.LevelOneNest{
					// Using `fixtures.LevelOneNest` instead of `fixtures.HasMany` because this
					// would be the equivalent of having an unknown extra field to
					// deserialize. Otherwise, we can't use another struct with
					// the same fields plus one extra, because the struct name
					// would be different, making the arrow struct field to have
					// a different name (FQN with different prefix), so instead of
					// "has_many.id" it would be "has_many_with_extra_field.id",
					// which defeats the purpose of trying to deserialize into
					// one existing field in the has-many struct, while deserializing
					// into a non-existent field in the same has-many struct.
					Id: new("nested_id"),
				},
			},
		}, // This field exists
	}
	scalarsTable, err := tableFromFqnToValues(scalarsMap)
	assert.Nil(t, err)
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: scalarsTable,
	}
	defer bulkRes.Release()
	var resultHolders []fixtures.AllTypes
	assert.NoError(t, bulkRes.UnmarshalInto(&resultHolders))
	assert.Equal(t, 1, len(resultHolders))
	assert.Equal(t, int64(12345), *resultHolders[0].Int)
	// Struct initialized but not populated with "extra" fields, which is what we want.
	assert.Equal(t, 1, len(*resultHolders[0].HasMany))
}

// Test that customers can construct a GRPCOnlineQueryBulkResult for testing
func TestUnmarshalExternallyConstructedGRPCOnlineQueryBulkResult(t *testing.T) {
	t.Parallel()
	fixtureRoot, initErr := GetRootFeatures()
	assert.NoError(t, initErr)
	testData := map[any]any{
		fixtureRoot.AllTypes.Int: []int64{1, 2, 3},
		"all_types.float":        []float64{1.1, 2.2, 3.3},
	}
	testDataTable, err := MakeFeatureTable(testData)
	assert.NoError(t, err)
	tableBytes, err := testDataTable.ToBytes()
	assert.NoError(t, err)
	result := &GRPCOnlineQueryBulkResult{
		RawResponse: &commonv1.OnlineQueryBulkResponse{
			ScalarsData: tableBytes,
		},
	}
	resultHolders := make([]fixtures.AllTypes, 0)
	assert.NoError(t, result.UnmarshalInto(&resultHolders))
	assert.Equal(t, 3, len(resultHolders))
	assert.Equal(t, int64(1), *resultHolders[0].Int)
	assert.Equal(t, int64(2), *resultHolders[1].Int)
	assert.Equal(t, int64(3), *resultHolders[2].Int)

	assert.Equal(t, 1.1, *resultHolders[0].Float)
	assert.Equal(t, 2.2, *resultHolders[1].Float)
	assert.Equal(t, 3.3, *resultHolders[2].Float)
}

func TestWarmUpUnmarshaller(t *testing.T) {
	t.Parallel()
	var rootFeatures struct {
		Transaction *unmarshalTransaction
		User        *unmarshalUSER
		LatLng      *unmarshalLatLNG
	}
	assert.NoError(t, WarmUpUnmarshaller(&rootFeatures))
	_, err := internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalTransaction]())
	assert.NoError(t, err)
	_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalUSER]())
	assert.NoError(t, err)
	_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalLatLNG]())
	assert.NoError(t, err)
}

func TestWarmUpUnmarshallerConcurrent(t *testing.T) {
	t.Parallel()

	var wg sync.WaitGroup
	const numConcurrentTests = 100
	wg.Add(numConcurrentTests)
	for range numConcurrentTests {
		go func() {
			defer wg.Done()
			var rootFeatures struct {
				// The more fields here, the more reliably we can catch the race condition
				// For multi-namespace unmarshals.
				Transaction               *unmarshalTransaction
				User                      *unmarshalUSER
				LatLng                    *unmarshalLatLNG
				StringFeatures            *fixtures.StringFeatures
				FloatFeatures             *fixtures.FloatFeatures
				IntFeatures               *fixtures.IntFeatures
				BoolFeatures              *fixtures.BoolFeatures
				TimestampFeatures         *fixtures.TimestampFeatures
				WindowedBoolFeatures      *fixtures.WindowedBoolFeatures
				WindowedIntFeatures       *fixtures.WindowedIntFeatures
				WindowedFloatFeatures     *fixtures.WindowedFloatFeatures
				WindowedStringFeatures    *fixtures.WindowedStringFeatures
				WindowedTimestampFeatures *fixtures.WindowedTimestampFeatures
			}

			assert.NoError(t, WarmUpUnmarshaller(&rootFeatures))

			// Check in reverse order of fields to more reliably catch race condition
			_, err := internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.WindowedTimestampFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.WindowedStringFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.WindowedFloatFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.WindowedIntFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.WindowedBoolFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.TimestampFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.BoolFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.IntFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.FloatFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[fixtures.StringFeatures]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalLatLNG]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalUSER]())
			assert.NoError(t, err)
			_, err = internal.NamespaceMemos.LoadOrStore(reflect.TypeFor[unmarshalTransaction]())
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
}

/*
 * TestUnmarshalConcurrently tests that unmarshalling the same data concurrently
 * works. Particularly the `internal.NamespaceMemos` object has to have thread-
 * safe methods.
 */
func TestUnmarshalConcurrently(t *testing.T) {
	t.Parallel()

	data := []FeatureResult{
		{
			Field: "all_types.int",
			Value: float64(123),
		},
		{
			Field: "all_types.float",
			Value: float64(123),
		},
		{
			Field: "all_types.string",
			Value: "abc",
		},
		{
			Field: "all_types.bool",
			Value: true,
		},
		{
			Field: "all_types.timestamp",
			Value: "2024-05-09T22:29:00Z",
		},
		{
			Field: "all_types.int_list",
			Value: []any{float64(1), float64(2), float64(3)},
		},
		{
			Field: "all_types.nested_int_pointer_list",
			Value: []any{[]any{float64(1), float64(2)}, []any{float64(3), float64(4)}},
		},
		{
			Field: "all_types.nested_int_list",
			Value: []any{[]any{float64(1), float64(2)}, []any{float64(3), float64(4)}},
		},
		{
			Field: "all_types.windowed_int__60__",
			Value: 1,
		},
		{
			Field: "all_types.windowed_int__300__",
			Value: 2,
		},
		{
			Field: "all_types.windowed_int__3600__",
			Value: 3,
		},
		{
			Field: "all_types.dataclass",
			Value: []any{float64(1.0), float64(2.0)},
		},
		{
			Field: "all_types.dataclass_list",
			Value: []any{[]any{float64(1.0), float64(2.0)}, []any{float64(3.0), float64(4.0)}},
		},
		{
			Field: "all_types.nested.id",
			Value: "nested_id",
		},
	}
	queryRes := OnlineQueryResult{Data: data}

	numBatch := 100
	for i := range numBatch {
		t.Run(fmt.Sprintf("batch-%d", i), func(t *testing.T) {
			t.Parallel()
			var wg sync.WaitGroup
			batchSize := 1000
			for range batchSize {
				wg.Go(func() {
					queryRes.UnmarshalInto(&fixtures.AllTypes{})
				})
			}
			wg.Wait()
		})
	}
}

/*
TestBenchmarkListOfStructsUnmarshal prints the time it takes to unmarshal the same list of structs that appear as:
1. a has-many feature
2. a list of root feature classes
*/
func TestBenchmarkListOfStructsUnmarshal(t *testing.T) {
	t.Parallel()
	// TODO: Make this an actual benchmark
	var transactions []unmarshalTransaction
	numRows := 100_000
	assert.Greater(t, numRows, internal.TableReaderChunkSize)
	for i := range numRows {
		transactions = append(transactions, unmarshalTransaction{
			Id:                    new(fmt.Sprintf("id-%d", i)),
			AmountP30D:            new(int64(i)),
			FeatureWithLongName1:  new(fmt.Sprintf("feature_with_long_name1-%d", i)),
			FeatureWithLongName2:  new(fmt.Sprintf("feature_with_long_name2-%d", i)),
			FeatureWithLongName3:  new(fmt.Sprintf("feature_with_long_name3-%d", i)),
			FeatureWithLongName4:  new(fmt.Sprintf("feature_with_long_name4-%d", i)),
			FeatureWithLongName5:  new(fmt.Sprintf("feature_with_long_name5-%d", i)),
			FeatureWithLongName6:  new(fmt.Sprintf("feature_with_long_name6-%d", i)),
			FeatureWithLongName7:  new(fmt.Sprintf("feature_with_long_name7-%d", i)),
			FeatureWithLongName8:  new(fmt.Sprintf("feature_with_long_name8-%d", i)),
			FeatureWithLongName9:  new(fmt.Sprintf("feature_with_long_name9-%d", i)),
			FeatureWithLongName10: new(fmt.Sprintf("feature_with_long_name10-%d", i)),
			FeatureWithLongName11: new(fmt.Sprintf("feature_with_long_name11-%d", i)),
			FeatureWithLongName12: new(fmt.Sprintf("feature_with_long_name12-%d", i)),
			FeatureWithLongName13: new(fmt.Sprintf("feature_with_long_name13-%d", i)),
		})
	}

	fqnToValue := map[string]any{
		"unmarshal_user.txns": [][]unmarshalTransaction{transactions},
	}
	table, err := tableFromFqnToValues(fqnToValue)
	if err != nil {
		t.Fatalf("failed to build table from feature to values map: %v", err)
	}
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: table,
	}
	defer bulkRes.Release()
	var resultUser []unmarshalUSER

	start := time.Now()
	assert.NoError(t, bulkRes.UnmarshalInto(&resultUser))
	elapsed := time.Since(start)
	t.Logf("unmarshalled as has-many elapsed: %v", elapsed)
	assert.Equal(t, 1, len(resultUser))
	assert.NotNil(t, resultUser[0].Txns)
	assert.Equal(t, len(transactions), len(*resultUser[0].Txns))
	assert.Equal(t, transactions, *resultUser[0].Txns)

	transactionFqnsToValue := map[string]any{
		"unmarshal_transaction.id":                        []string{},
		"unmarshal_transaction.amount_p30d":               []int64{},
		"unmarshal_transaction.feature_with_long_name_1":  []string{},
		"unmarshal_transaction.feature_with_long_name_2":  []string{},
		"unmarshal_transaction.feature_with_long_name_3":  []string{},
		"unmarshal_transaction.feature_with_long_name_4":  []string{},
		"unmarshal_transaction.feature_with_long_name_5":  []string{},
		"unmarshal_transaction.feature_with_long_name_6":  []string{},
		"unmarshal_transaction.feature_with_long_name_7":  []string{},
		"unmarshal_transaction.feature_with_long_name_8":  []string{},
		"unmarshal_transaction.feature_with_long_name_9":  []string{},
		"unmarshal_transaction.feature_with_long_name_10": []string{},
		"unmarshal_transaction.feature_with_long_name_11": []string{},
		"unmarshal_transaction.feature_with_long_name_12": []string{},
		"unmarshal_transaction.feature_with_long_name_13": []string{},
	}
	for _, txn := range transactions {
		transactionFqnsToValue["unmarshal_transaction.id"] = append(transactionFqnsToValue["unmarshal_transaction.id"].([]string), *txn.Id)
		transactionFqnsToValue["unmarshal_transaction.amount_p30d"] = append(transactionFqnsToValue["unmarshal_transaction.amount_p30d"].([]int64), *txn.AmountP30D)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_1"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_1"].([]string), *txn.FeatureWithLongName1)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_2"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_2"].([]string), *txn.FeatureWithLongName2)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_3"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_3"].([]string), *txn.FeatureWithLongName3)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_4"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_4"].([]string), *txn.FeatureWithLongName4)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_5"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_5"].([]string), *txn.FeatureWithLongName5)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_6"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_6"].([]string), *txn.FeatureWithLongName6)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_7"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_7"].([]string), *txn.FeatureWithLongName7)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_8"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_8"].([]string), *txn.FeatureWithLongName8)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_9"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_9"].([]string), *txn.FeatureWithLongName9)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_10"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_10"].([]string), *txn.FeatureWithLongName10)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_11"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_11"].([]string), *txn.FeatureWithLongName11)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_12"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_12"].([]string), *txn.FeatureWithLongName12)
		transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_13"] = append(transactionFqnsToValue["unmarshal_transaction.feature_with_long_name_13"].([]string), *txn.FeatureWithLongName13)
	}

	transactionTable, err := tableFromFqnToValues(transactionFqnsToValue)
	if err != nil {
		t.Fatalf("failed to build table from feature to values map: %v", err)
	}

	bulkRes = OnlineQueryBulkResult{
		ScalarsTable: transactionTable,
	}
	defer bulkRes.Release()
	var resultTransaction []unmarshalTransaction

	start = time.Now()
	assert.NoError(t, bulkRes.UnmarshalInto(&resultTransaction))
	elapsed = time.Since(start)
	t.Logf("unmarshalled as bulk rows elapsed: %v", elapsed)
	assert.Equal(t, len(transactions), len(resultTransaction))
	assert.Equal(t, transactions, resultTransaction)
}

type infLoopAccount struct {
	Id   *string
	Name *string
	User *infLoopUser
}

type infLoopUser struct {
	Id      *string
	Name    *string
	Account *infLoopAccount
}

// Testing User -> Account -> User
func TestSerdeInfiniteLoopFeatures(t *testing.T) {
	t.Parallel()
	fqnToValue := map[string]any{
		"inf_loop_user.id": []string{"user-1", "user-2"},
		"inf_loop_user.account": []infLoopAccount{
			{
				Id:   new("acc-1"),
				Name: new("hello"),
			},
			{
				Id:   new("acc-2"),
				Name: new("world"),
			},
		},
	}
	table, err := tableFromFqnToValues(fqnToValue)
	if err != nil {
		t.Fatalf("failed to build table from feature to values map: %v", err)
	}
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: table,
	}
	defer bulkRes.Release()
	var resultUser []infLoopUser

	assert.NoError(t, bulkRes.UnmarshalInto(&resultUser))
}

type infLoopA struct {
	Id *string
	B  *infLoopB
}

type infLoopB struct {
	Id *string
	C  *infLoopC
}

type infLoopC struct {
	Id *string
	A  *infLoopA
}

// Testing A -> B -> C -> A
func TestSerdeInfiniteLoopFeaturesA(t *testing.T) {
	t.Parallel()
	fqnToValue := map[string]any{
		"inf_loop_a.id": []string{"a-1"},
		"inf_loop_a.b": []infLoopB{
			{
				Id: new("b-1"),
				C: &infLoopC{
					Id: new("c-1"),
				},
			},
		},
	}
	table, err := tableFromFqnToValues(fqnToValue)
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: table,
	}
	defer bulkRes.Release()
	var resultA []infLoopA

	assert.NoError(t, bulkRes.UnmarshalInto(&resultA))

	assert.Equal(t, 1, len(resultA))
	assert.Equal(t, "a-1", *resultA[0].Id)
	assert.Equal(t, "b-1", *resultA[0].B.Id)
	assert.Equal(t, "c-1", *resultA[0].B.C.Id)
}

type infLoopRoot struct {
	Id *string
	P  *infLoopP
}

type infLoopP struct {
	Id     *string
	Common *infLoopCommon
	Q      *infLoopQ
}

type infLoopQ struct {
	Id     *string
	Common *infLoopCommon
}

type infLoopCommon struct {
	Id *string
	R  *infLoopR
	Z  *infLoopZ
}

type infLoopR struct {
	Id *string
}

type infLoopZ struct {
	Id *string
}

// Testing
//
//	P -> Q -> Common -> R
//	|
//	--> Common -> Z
//
// and R and Z still gets serialized
// even with visitedNamespaces handling.
func TestSerdeInfiniteLoopFeaturesP(t *testing.T) {
	t.Parallel()
	fqnToValue := map[string]any{
		"inf_loop_root.id": []string{"root-only"},
		"inf_loop_root.p": []infLoopP{
			{
				Id: new("p-1"),
				Common: &infLoopCommon{
					Id: new("common-1"),
					R: &infLoopR{
						Id: new("r-1"),
					},
					Z: &infLoopZ{
						Id: new("z-1"),
					},
				},
				Q: &infLoopQ{
					Id: new("q-1"),
					Common: &infLoopCommon{
						Id: new("common-2"),
						R: &infLoopR{
							Id: new("r-2"),
						},
						Z: &infLoopZ{
							Id: new("z-2"),
						},
					},
				},
			},
		},
	}
	table, err := tableFromFqnToValues(fqnToValue)
	assert.NoError(t, err)
	bulkRes := OnlineQueryBulkResult{
		ScalarsTable: table,
	}
	defer bulkRes.Release()
	var root []infLoopRoot

	assert.NoError(t, bulkRes.UnmarshalInto(&root))

	assert.Equal(t, 1, len(root))
	assert.Equal(t, "root-only", *root[0].Id)
	assert.Equal(t, "p-1", *root[0].P.Id)
	assert.Equal(t, "common-1", *root[0].P.Common.Id)
	assert.Equal(t, "r-1", *root[0].P.Common.R.Id)
	assert.Equal(t, "z-1", *root[0].P.Common.Z.Id)
	assert.Equal(t, "q-1", *root[0].P.Q.Id)
	assert.Equal(t, "common-2", *root[0].P.Q.Common.Id)
	assert.Equal(t, "r-2", *root[0].P.Q.Common.R.Id)
	assert.Equal(t, "z-2", *root[0].P.Q.Common.Z.Id)
}
