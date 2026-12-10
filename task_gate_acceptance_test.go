package json_test

import (
	"bytes"
	stdjson "encoding/json"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	gojson "github.com/goccy/go-json"
)

// This file guards the acceptance contract of the shared codec migration:
//   - structs whose fields carry both the standard "json" tag and a second,
//     custom tag key stay field-for-field equal with encoding/json in both
//     directions;
//   - empty slice / empty map / nil pointer with omitempty are written with the
//     same presence as encoding/json and a omitted nil pointer reads back nil;
//   - 100,000 concurrent encode/decode operations with distinct records never
//     mix bytes between records.
//
// The identifiers are prefixed taskGate so the file cannot collide with
// task-specific verification files dropped alongside it.

type taskGateChild struct {
	Code  string `json:"code" custom:"custom_code"`
	Value int    `json:"value" custom:"custom_value"`
}

type taskGateDual struct {
	ID       int64           `json:"id" custom:"custom_id" tag2:"t2_id"`
	Name     string          `json:"name" custom:"custom_name"`
	Score    float64         `json:"score" custom:"custom_score"`
	Active   bool            `json:"active" custom:"custom_active"`
	Count    int             `json:"count" custom:"custom_count"`
	Ratio    float32         `json:"ratio" custom:"custom_ratio"`
	Label    []string        `json:"label" custom:"custom_label"`
	Meta     map[string]int  `json:"meta" custom:"custom_meta"`
	Note     *string         `json:"note" custom:"custom_note"`
	Parent   *taskGateChild  `json:"parent" custom:"custom_parent"`
	Children []taskGateChild `json:"children" custom:"custom_children"`
}

func taskGateDualFixture() taskGateDual {
	note := "note-value"
	return taskGateDual{
		ID:       1001,
		Name:     "widget",
		Score:    3.14159,
		Active:   true,
		Count:    7,
		Ratio:    2.5,
		Label:    []string{"a", "b", "c"},
		Meta:     map[string]int{"x": 1, "y": 2},
		Note:     &note,
		Parent:   &taskGateChild{Code: "P", Value: 9},
		Children: []taskGateChild{{Code: "c1", Value: 1}, {Code: "c2", Value: 2}},
	}
}

func taskGateJSONSemanticEqual(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := stdjson.Unmarshal(a, &va); err != nil {
		t.Fatalf("invalid json a: %v\n%s", err, a)
	}
	if err := stdjson.Unmarshal(b, &vb); err != nil {
		t.Fatalf("invalid json b: %v\n%s", err, b)
	}
	return reflect.DeepEqual(va, vb)
}

func TestTaskGateDualTagBidirectionalRoundTrip(t *testing.T) {
	fix := taskGateDualFixture()

	stdBytes, err := stdjson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	gjBytes, err := gojson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	if !taskGateJSONSemanticEqual(t, stdBytes, gjBytes) {
		t.Fatalf("encoded JSON differs:\nstd: %s\ngo-json: %s", stdBytes, gjBytes)
	}

	var viaGo taskGateDual
	if err := gojson.Unmarshal(stdBytes, &viaGo); err != nil {
		t.Fatalf("go-json decode of std bytes failed: %v\nbytes: %s", err, stdBytes)
	}
	if !reflect.DeepEqual(fix, viaGo) {
		t.Fatalf("std -> go-json field mismatch:\nwant: %#v\ngot : %#v", fix, viaGo)
	}

	var viaStd taskGateDual
	if err := stdjson.Unmarshal(gjBytes, &viaStd); err != nil {
		t.Fatalf("stdlib decode of go-json bytes failed: %v\nbytes: %s", err, gjBytes)
	}
	if !reflect.DeepEqual(fix, viaStd) {
		t.Fatalf("go-json -> std field mismatch:\nwant: %#v\ngot : %#v", fix, viaStd)
	}

	var selfRT taskGateDual
	if err := gojson.Unmarshal(gjBytes, &selfRT); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fix, selfRT) {
		t.Fatalf("go-json self round trip mismatch:\nwant: %#v\ngot : %#v", fix, selfRT)
	}

	var keys map[string]stdjson.RawMessage
	if err := stdjson.Unmarshal(gjBytes, &keys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "name", "score", "active", "count", "ratio", "label", "meta", "note", "parent", "children"} {
		if _, ok := keys[key]; !ok {
			t.Fatalf("go-json output missing key %q in %s", key, gjBytes)
		}
	}
}

type taskGateOmitKinds struct {
	EmptySlice []string       `json:"empty_slice,omitempty"`
	NilSlice   []string       `json:"nil_slice,omitempty"`
	EmptyMap   map[string]int `json:"empty_map,omitempty"`
	NilMap     map[string]int `json:"nil_map,omitempty"`
	NilPtr     *int           `json:"nil_ptr,omitempty"`
	ZeroPtr    *int           `json:"zero_ptr,omitempty"`
	Present    string         `json:"present"`
}

func TestTaskGateOmitEmptyKindsParity(t *testing.T) {
	zero := 0
	fix := taskGateOmitKinds{
		EmptySlice: []string{},
		NilSlice:   nil,
		EmptyMap:   map[string]int{},
		NilMap:     nil,
		NilPtr:     nil,
		ZeroPtr:    &zero,
		Present:    "yes",
	}
	stdBytes, err := stdjson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	gjBytes, err := gojson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stdBytes, gjBytes) {
		t.Fatalf("omitempty wire bytes differ:\nstd: %s\ngo-json: %s", stdBytes, gjBytes)
	}
	const want = `{"zero_ptr":0,"present":"yes"}`
	if string(gjBytes) != want {
		t.Fatalf("unexpected omit output: %s; want %s", gjBytes, want)
	}

	presence := func(data []byte) map[string]bool {
		var m map[string]stdjson.RawMessage
		if err := stdjson.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		set := make(map[string]bool, len(m))
		for key := range m {
			set[key] = true
		}
		return set
	}
	if !reflect.DeepEqual(presence(stdBytes), presence(gjBytes)) {
		t.Fatalf("field-presence conclusions differ: %v vs %v", presence(stdBytes), presence(gjBytes))
	}

	var rt taskGateOmitKinds
	if err := gojson.Unmarshal(gjBytes, &rt); err != nil {
		t.Fatal(err)
	}
	if rt.NilPtr != nil {
		t.Fatalf("omitted nil pointer read back as a zero-value object: %#v", rt.NilPtr)
	}
	if rt.ZeroPtr == nil || *rt.ZeroPtr != 0 {
		t.Fatalf("non-nil zero pointer lost its value: %#v", rt.ZeroPtr)
	}
	if rt.EmptySlice != nil {
		t.Fatalf("omitted empty slice read back non-nil: %#v", rt.EmptySlice)
	}
	if rt.EmptyMap != nil {
		t.Fatalf("omitted empty map read back non-nil: %#v", rt.EmptyMap)
	}

	var stdRT taskGateOmitKinds
	if err := stdjson.Unmarshal(gjBytes, &stdRT); err != nil {
		t.Fatalf("stdlib rejected go-json bytes: %v", err)
	}
	if stdRT.NilPtr != nil {
		t.Fatal("stdlib read the omitted nil pointer as non-nil")
	}
}

type taskGateAlwaysKinds struct {
	EmptySlice []string       `json:"empty_slice"`
	NilSlice   []string       `json:"nil_slice"`
	EmptyMap   map[string]int `json:"empty_map"`
	NilMap     map[string]int `json:"nil_map"`
	NilPtr     *int           `json:"nil_ptr"`
}

func TestTaskGateEmptyKindsWithoutOmit(t *testing.T) {
	fix := taskGateAlwaysKinds{EmptySlice: []string{}, EmptyMap: map[string]int{}}
	stdBytes, err := stdjson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	gjBytes, err := gojson.Marshal(fix)
	if err != nil {
		t.Fatal(err)
	}
	if !taskGateJSONSemanticEqual(t, stdBytes, gjBytes) {
		t.Fatalf("always-written empty forms differ:\nstd: %s\ngo-json: %s", stdBytes, gjBytes)
	}
	var rt taskGateAlwaysKinds
	if err := gojson.Unmarshal(gjBytes, &rt); err != nil {
		t.Fatal(err)
	}
	if rt.EmptySlice == nil || len(rt.EmptySlice) != 0 {
		t.Fatalf("empty slice should decode as a non-nil empty slice: %#v", rt.EmptySlice)
	}
	if rt.EmptyMap == nil || len(rt.EmptyMap) != 0 {
		t.Fatalf("empty map should decode as a non-nil empty map: %#v", rt.EmptyMap)
	}
	if rt.NilSlice != nil || rt.NilMap != nil || rt.NilPtr != nil {
		t.Fatalf("nil forms must stay nil: slice=%#v map=%#v ptr=%#v", rt.NilSlice, rt.NilMap, rt.NilPtr)
	}
}

type taskGateNullReuse struct {
	Nested *taskGateChild `json:"nested,omitempty"`
	Num    *int           `json:"num,omitempty"`
	Slice  []string       `json:"slice,omitempty"`
	Map    map[string]int `json:"m,omitempty"`
}

// TestTaskGateExplicitNullResetsNilable mirrors encoding/json: an explicit
// JSON null sets a pointer/slice/map field to nil even when the destination
// already held a value; a missing key leaves the destination untouched.
func TestTaskGateExplicitNullResetsNilable(t *testing.T) {
	existing := &taskGateChild{Code: "old", Value: 1}
	num := 42
	v := taskGateNullReuse{
		Nested: existing,
		Num:    &num,
		Slice:  []string{"old"},
		Map:    map[string]int{"old": 1},
	}
	if err := gojson.Unmarshal([]byte(`{"nested":null,"num":null,"slice":null,"m":null}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.Nested != nil || v.Num != nil || v.Slice != nil || v.Map != nil {
		t.Fatalf("explicit null must reset nilable fields to nil: %#v", v)
	}

	reused := taskGateNullReuse{
		Nested: &taskGateChild{Code: "keep", Value: 7},
		Num:    &num,
		Slice:  []string{"keep"},
		Map:    map[string]int{"keep": 1},
	}
	if err := gojson.Unmarshal([]byte(`{}`), &reused); err != nil {
		t.Fatal(err)
	}
	if reused.Nested == nil || reused.Nested.Code != "keep" || reused.Nested.Value != 7 {
		t.Fatalf("missing key must preserve the existing struct pointer and value: %#v", reused.Nested)
	}
	if reused.Num == nil || *reused.Num != 42 || len(reused.Slice) != 1 || reused.Map["keep"] != 1 {
		t.Fatalf("missing key must preserve pre-existing scalar/container values: %#v", reused)
	}
}

type taskGateConc struct {
	ID       int64          `json:"id" custom:"cid"`
	Tag      string         `json:"tag" custom:"ctag"`
	Markers  []string       `json:"markers"`
	Values   map[string]int `json:"values"`
	Child    *taskGateChild `json:"child"`
	Optional *int           `json:"optional,omitempty"`
}

func taskGateConcRecord(i int64) taskGateConc {
	v := int(i % 1000)
	return taskGateConc{
		ID:       i,
		Tag:      fmt.Sprintf("tag-%d-%d", i, i*7+13),
		Markers:  []string{fmt.Sprintf("m%d-a", i), fmt.Sprintf("m%d-b", i)},
		Values:   map[string]int{"k": int(i) % 97, "other": v},
		Child:    &taskGateChild{Code: fmt.Sprintf("c%d", i), Value: int(i % 100000)},
		Optional: &v,
	}
}

// TestTaskGateConcurrent100k runs 100,000 independent records through the
// full cross-implementation round trip concurrently and fails on any single
// byte cross-talk, field mismatch or type error.
func TestTaskGateConcurrent100k(t *testing.T) {
	const total = 100000
	const workers = 100
	const perWorker = total / workers
	var wg sync.WaitGroup
	var failures int64
	var checked int64

	check := func(i int64) {
		fix := taskGateConcRecord(i)
		b, err := gojson.Marshal(fix)
		if err != nil {
			atomic.AddInt64(&failures, 1)
			t.Errorf("go-json marshal %d: %v", i, err)
			return
		}
		if !bytes.Contains(b, []byte(fmt.Sprintf("tag-%d-", i))) {
			atomic.AddInt64(&failures, 1)
			t.Errorf("record %d output lost its own marker: %s", i, b)
			return
		}
		var gjRT taskGateConc
		if err := gojson.Unmarshal(b, &gjRT); err != nil {
			atomic.AddInt64(&failures, 1)
			t.Errorf("go-json unmarshal %d: %v bytes=%s", i, err, b)
			return
		}
		if !reflect.DeepEqual(fix, gjRT) {
			atomic.AddInt64(&failures, 1)
			t.Errorf("go-json round trip mismatch for %d", i)
			return
		}
		var stdRT taskGateConc
		if err := stdjson.Unmarshal(b, &stdRT); err != nil {
			atomic.AddInt64(&failures, 1)
			t.Errorf("stdlib type error on go-json bytes %d: %v bytes=%s", i, err, b)
			return
		}
		if !reflect.DeepEqual(fix, stdRT) {
			atomic.AddInt64(&failures, 1)
			t.Errorf("stdlib round trip mismatch for %d", i)
			return
		}
		stdBytes, err := stdjson.Marshal(fix)
		if err != nil {
			atomic.AddInt64(&failures, 1)
			t.Errorf("stdlib marshal %d: %v", i, err)
			return
		}
		var gjFromStd taskGateConc
		if err := gojson.Unmarshal(stdBytes, &gjFromStd); err != nil {
			atomic.AddInt64(&failures, 1)
			t.Errorf("go-json decode of std bytes %d: %v", i, err)
			return
		}
		if !reflect.DeepEqual(fix, gjFromStd) {
			atomic.AddInt64(&failures, 1)
			t.Errorf("go-json decode of std bytes mismatch for %d", i)
			return
		}
		atomic.AddInt64(&checked, 1)
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			base := int64(w * perWorker)
			for j := 0; j < perWorker; j++ {
				check(base + int64(j))
			}
		}(w)
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("concurrent gate had %d failures among %d checked records", failures, checked)
	}
	t.Logf("concurrent gate OK: %d records, bidirectional round trips, %d workers", checked, workers)
}

// TestTaskGateSameInstanceConcurrentEncode hammers one shared value from two
// goroutines: read-only concurrent encoding must stay deterministic.
func TestTaskGateSameInstanceConcurrentEncode(t *testing.T) {
	fix := taskGateDualFixture()
	const iterations = 20000
	var wg sync.WaitGroup
	var failures int64
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				b, err := gojson.Marshal(fix)
				if err != nil {
					atomic.AddInt64(&failures, 1)
					return
				}
				var got taskGateDual
				if err := gojson.Unmarshal(b, &got); err != nil || !reflect.DeepEqual(fix, got) {
					atomic.AddInt64(&failures, 1)
					t.Errorf("same-instance concurrent round trip failed at %d: %v", i, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if failures != 0 {
		t.Fatalf("same-instance concurrent encode failures: %d", failures)
	}
}

var taskGateBenchFixture = taskGateDualFixture()

func BenchmarkTaskGateEncodeGoJson(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := gojson.Marshal(taskGateBenchFixture); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTaskGateEncodeStd(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := stdjson.Marshal(taskGateBenchFixture); err != nil {
			b.Fatal(err)
		}
	}
}
