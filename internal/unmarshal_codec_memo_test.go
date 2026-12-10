package internal

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/chalk-ai/chalk-go/internal/tests/fixtures"
	assert "github.com/stretchr/testify/require"
)

// Tests for CodecMemo, the process-wide cache of column decoders.
//
// A cached decoder is only valid for the Go struct type and the Arrow type it
// was built for. Each test below uses its own column namespace, so tests
// don't share cache entries with each other.

type CmTransaction struct {
	Id     *string
	Amount *float64
	Fee    *float64
	Memo   *string
}

type CmUser struct {
	Id           *string
	CreatedAt    *time.Time
	Transactions *[]CmTransaction
}

// Receives the same columns as CmUser, but its fields are at different indices.
type CmUserWithNickname struct {
	Id           *string
	Nickname     *string
	CreatedAt    *time.Time
	Transactions *[]CmTransaction
}

type CmAccount struct {
	Id *string
}

// A struct child of the has-many transactions column.
type cmChild struct {
	name string
	typ  arrow.DataType
}

var (
	cmId     = cmChild{"id", arrow.BinaryTypes.String}
	cmAmount = cmChild{"amount", arrow.PrimitiveTypes.Float64}
	cmFee    = cmChild{"fee", arrow.PrimitiveTypes.Float64}
	cmMemo   = cmChild{"memo", arrow.BinaryTypes.String}

	cmChildValues = map[string]any{"id": "t1", "amount": 100.0, "fee": 2.5, "memo": "coffee"}
)

// cmUserColumns returns the fields and values of a one-row table with
// `<ns>.id` and a has-many `<ns>.transactions`. The has-many holds one
// transaction whose struct children are `children`, in that order.
func cmUserColumns(ns string, children ...cmChild) ([]arrow.Field, map[string]any) {
	structFields := make([]arrow.Field, len(children))
	transaction := map[string]any{}
	for i, c := range children {
		structFields[i] = arrow.Field{Name: "cm_transaction." + c.name, Type: c.typ, Nullable: true}
		transaction[structFields[i].Name] = cmChildValues[c.name]
	}
	fields := []arrow.Field{
		{Name: ns + ".id", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: ns + ".transactions", Type: arrow.LargeListOf(arrow.StructOf(structFields...)), Nullable: true},
	}
	row := map[string]any{
		ns + ".id":           "u1",
		ns + ".transactions": []any{transaction},
	}
	return fields, row
}

func cmTable(t *testing.T, fields []arrow.Field, row map[string]any) arrow.Table {
	t.Helper()
	rowJSON, err := json.Marshal([]map[string]any{row})
	assert.NoError(t, err)
	table, err := array.TableFromJSON(fixtures.TestAllocator, arrow.NewSchema(fields, nil), []string{string(rowJSON)})
	assert.NoError(t, err)
	t.Cleanup(table.Release)
	return table
}

func cmUserTable(t *testing.T, ns string, children ...cmChild) arrow.Table {
	t.Helper()
	fields, row := cmUserColumns(ns, children...)
	return cmTable(t, fields, row)
}

func cmUnmarshal[T any](table arrow.Table) ([]T, error) {
	var out []T
	err := UnmarshalTableInto(table, &out)
	return out, err
}

// cmCountCodecs returns how many decoders CodecMemo holds for a column.
func cmCountCodecs(columnName string) int {
	count := 0
	(*sync.Map)(CodecMemo).Range(func(key, _ any) bool {
		if key.(codecMemoKey).columnName == columnName {
			count++
		}
		return true
	})
	return count
}

func TestCodecMemoHasManyFieldAdded(t *testing.T) {
	t.Parallel()
	const ns = "cm_added_user"

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount))
	assert.NoError(t, err)

	users, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount, cmMemo))
	assert.NoError(t, err)
	transaction := (*users[0].Transactions)[0]
	assert.Equal(t, 100.0, *transaction.Amount)
	assert.NotNil(t, transaction.Memo, "the added has-many field was dropped")
	assert.Equal(t, "coffee", *transaction.Memo)
}

func TestCodecMemoHasManyFieldRemoved(t *testing.T) {
	t.Parallel()
	const ns = "cm_removed_user"

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount, cmMemo))
	assert.NoError(t, err)

	users, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount))
	assert.NoError(t, err)
	transaction := (*users[0].Transactions)[0]
	assert.Equal(t, 100.0, *transaction.Amount)
	assert.Nil(t, transaction.Memo)
}

// Inserting a field shifts the position of every field after it.
func TestCodecMemoHasManyFieldInserted(t *testing.T) {
	t.Parallel()
	const ns = "cm_inserted_user"

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount))
	assert.NoError(t, err)

	users, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmFee, cmAmount))
	assert.NoError(t, err)
	transaction := (*users[0].Transactions)[0]
	assert.Equal(t, 100.0, *transaction.Amount, "amount was read from the wrong struct child")
	assert.NotNil(t, transaction.Fee)
	assert.Equal(t, 2.5, *transaction.Fee)
}

// Same fields with the same types, in a different order.
func TestCodecMemoHasManyFieldsReordered(t *testing.T) {
	t.Parallel()
	const ns = "cm_reordered_user"

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount, cmFee))
	assert.NoError(t, err)

	users, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmFee, cmAmount))
	assert.NoError(t, err)
	transaction := (*users[0].Transactions)[0]
	assert.Equal(t, 100.0, *transaction.Amount)
	assert.Equal(t, 2.5, *transaction.Fee)
}

// The same has-many sent as a large_list, then as a list.
func TestCodecMemoHasManyListTypeChanged(t *testing.T) {
	t.Parallel()
	const ns = "cm_list_type_user"

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount))
	assert.NoError(t, err)

	fields, row := cmUserColumns(ns, cmId, cmAmount)
	fields[1].Type = arrow.ListOf(fields[1].Type.(*arrow.LargeListType).Elem())
	users, err := cmUnmarshal[CmUser](cmTable(t, fields, row))
	assert.NoError(t, err)
	assert.Equal(t, 100.0, *(*users[0].Transactions)[0].Amount)
}

// The decoder reads timestamps in the unit of the Arrow type it was built for.
func TestCodecMemoTimestampUnitChanged(t *testing.T) {
	t.Parallel()
	const ns = "cm_timestamp_user"
	createdAt := time.Date(2026, 12, 10, 15, 50, 0, 0, time.UTC)

	decode := func(unit arrow.TimeUnit) time.Time {
		table := cmTable(t,
			[]arrow.Field{
				{Name: ns + ".id", Type: arrow.BinaryTypes.String, Nullable: true},
				{Name: ns + ".created_at", Type: &arrow.TimestampType{Unit: unit, TimeZone: "UTC"}, Nullable: true},
			},
			map[string]any{ns + ".id": "u1", ns + ".created_at": createdAt.Format(time.RFC3339)},
		)
		users, err := cmUnmarshal[CmUser](table)
		assert.NoError(t, err)
		return users[0].CreatedAt.UTC()
	}

	assert.Equal(t, createdAt, decode(arrow.Microsecond))
	assert.Equal(t, createdAt, decode(arrow.Millisecond))
}

// The same table decoded into two struct types whose fields are at different indices.
func TestCodecMemoDifferentStructTypes(t *testing.T) {
	t.Parallel()
	table := cmUserTable(t, "cm_struct_type_user", cmId, cmAmount)

	_, err := cmUnmarshal[CmUser](table)
	assert.NoError(t, err)

	users, err := cmUnmarshal[CmUserWithNickname](table)
	assert.NoError(t, err)
	assert.Equal(t, "u1", *users[0].Id)
	assert.Nil(t, users[0].Nickname)
	assert.NotNil(t, users[0].Transactions)
	assert.Equal(t, 100.0, *(*users[0].Transactions)[0].Amount)
}

type CmMultiNsResult struct {
	CmMultiNsUser    CmUser
	CmMultiNsAccount CmAccount
}

func cmMultiNsTable(t *testing.T, userNs, accountNs string, children ...cmChild) arrow.Table {
	t.Helper()
	fields, row := cmUserColumns(userNs, children...)
	fields = append(fields, arrow.Field{Name: accountNs + ".id", Type: arrow.BinaryTypes.String, Nullable: true})
	row[accountNs+".id"] = "a1"
	return cmTable(t, fields, row)
}

// Same as TestCodecMemoHasManyFieldAdded, through multi-namespace unmarshalling.
func TestCodecMemoMultiNsHasManyFieldAdded(t *testing.T) {
	t.Parallel()
	const userNs, accountNs = "cm_multi_ns_user", "cm_multi_ns_account"

	_, err := cmUnmarshal[CmMultiNsResult](cmMultiNsTable(t, userNs, accountNs, cmId, cmAmount))
	assert.NoError(t, err)

	results, err := cmUnmarshal[CmMultiNsResult](cmMultiNsTable(t, userNs, accountNs, cmId, cmAmount, cmMemo))
	assert.NoError(t, err)
	assert.Equal(t, "a1", *results[0].CmMultiNsAccount.Id)
	transaction := (*results[0].CmMultiNsUser.Transactions)[0]
	assert.Equal(t, 100.0, *transaction.Amount)
	assert.NotNil(t, transaction.Memo, "the added has-many field was dropped")
	assert.Equal(t, "coffee", *transaction.Memo)
}

type CmMultiNsStructResult struct {
	CmMultiNsStructUser    CmUser
	CmMultiNsStructAccount CmAccount
}

type CmMultiNsStructResultWithNickname struct {
	CmMultiNsStructUser    CmUserWithNickname
	CmMultiNsStructAccount CmAccount
}

// Same as TestCodecMemoDifferentStructTypes, through multi-namespace unmarshalling.
func TestCodecMemoMultiNsDifferentStructTypes(t *testing.T) {
	t.Parallel()
	table := cmMultiNsTable(t, "cm_multi_ns_struct_user", "cm_multi_ns_struct_account", cmId, cmAmount)

	_, err := cmUnmarshal[CmMultiNsStructResult](table)
	assert.NoError(t, err)

	results, err := cmUnmarshal[CmMultiNsStructResultWithNickname](table)
	assert.NoError(t, err)
	user := results[0].CmMultiNsStructUser
	assert.Nil(t, user.Nickname)
	assert.NotNil(t, user.Transactions)
	assert.Equal(t, 100.0, *(*user.Transactions)[0].Amount)
}

var cmReuseRuns atomic.Int64

// Decoders are still shared when the struct type and Arrow type match.
func TestCodecMemoReusesCodecForSameShape(t *testing.T) {
	t.Parallel()
	// CodecMemo outlives a single run of this test (e.g. with -count), and this
	// test counts its entries, so use a new column on every run.
	ns := fmt.Sprintf("cm_reuse_user_%d", cmReuseRuns.Add(1))
	column := ns + ".transactions"

	for range 3 {
		_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount))
		assert.NoError(t, err)
	}
	assert.Equal(t, 1, cmCountCodecs(column))

	_, err := cmUnmarshal[CmUser](cmUserTable(t, ns, cmId, cmAmount, cmMemo))
	assert.NoError(t, err)
	assert.Equal(t, 2, cmCountCodecs(column), "a new Arrow type gets its own decoder")

	_, err = cmUnmarshal[CmUserWithNickname](cmUserTable(t, ns, cmId, cmAmount))
	assert.NoError(t, err)
	assert.Equal(t, 3, cmCountCodecs(column), "a new struct type gets its own decoder")
}

// An Arrow type that Arrow can't fingerprint.
type cmNoFingerprintType struct {
	arrow.DataType
}

func (cmNoFingerprintType) Fingerprint() string { return "" }

func TestLoadOrStoreCodecWithoutFingerprint(t *testing.T) {
	t.Parallel()
	memo := &CodecMemoT{}
	structType := reflect.TypeFor[CmUser]()
	calls := 0
	generate := func() (*Codec, error) {
		calls++
		return &codecNoOp, nil
	}

	column := arrow.Field{Name: "cm_fingerprint_user.id", Type: cmNoFingerprintType{arrow.BinaryTypes.String}}
	for range 2 {
		_, err := loadOrStoreCodec(memo, structType, column, generate)
		assert.NoError(t, err)
	}
	assert.Equal(t, 2, calls, "a decoder for a type without a fingerprint must not be cached")

	calls = 0
	column.Type = arrow.BinaryTypes.String
	for range 2 {
		_, err := loadOrStoreCodec(memo, structType, column, generate)
		assert.NoError(t, err)
	}
	assert.Equal(t, 1, calls)
}

// Two shapes of the same column decoded concurrently, as in a server that
// runs several query versions at once.
func TestCodecMemoConcurrentShapes(t *testing.T) {
	t.Parallel()
	const ns = "cm_concurrent_user"
	narrow := cmUserTable(t, ns, cmId, cmAmount)
	wide := cmUserTable(t, ns, cmId, cmFee, cmAmount)

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Go(func() {
			table := narrow
			if i%2 == 1 {
				table = wide
			}
			users, err := cmUnmarshal[CmUser](table)
			if err != nil {
				errs <- err
				return
			}
			transaction := (*users[0].Transactions)[0]
			if *transaction.Amount != 100.0 {
				errs <- fmt.Errorf("decode %d: amount = %v, want 100", i, *transaction.Amount)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
}
