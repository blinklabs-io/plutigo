// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cek

import (
	"math"
	"math/big"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// TestLazyDataUnwrapsToTheSameList checks that a list of data, or of data
// pairs, built by mkCons is its own source: listData, mapData and constrData
// wrap the list value itself, and unwrapping the data returns that value
// without allocating.
func TestLazyDataUnwrapsToTheSameList(t *testing.T) {
	items := newDataListAlloc[syn.DeBruijn]()
	consOntoSlice(&items.c, data.PlutusData(data.NewInteger(big.NewInt(1))), nil)
	pairs := newDataMapAlloc[syn.DeBruijn]()
	consOntoSlice(
		&pairs.c,
		[2]data.PlutusData{
			data.NewInteger(big.NewInt(1)),
			data.NewInteger(big.NewInt(2)),
		},
		nil,
	)

	itemSrc, err := lazyDataItems[syn.DeBruijn](&items.v, nil)
	if err != nil || itemSrc != any(&items.v) {
		t.Fatalf("lazyDataItems = %v, %v; want the list itself", itemSrc, err)
	}
	pairSrc, err := lazyDataPairs[syn.DeBruijn](&pairs.v)
	if err != nil || pairSrc != any(&pairs.v) {
		t.Fatalf("lazyDataPairs = %v, %v; want the list itself", pairSrc, err)
	}

	for name, tc := range map[string]struct {
		pd   data.PlutusData
		want Value[syn.DeBruijn]
	}{
		"list":   {newLazyList(itemSrc), &items.v},
		"constr": {newLazyConstr(big.NewInt(0), itemSrc), &items.v},
		"map":    {newLazyMap(pairSrc), &pairs.v},
	} {
		t.Run(name, func(t *testing.T) {
			var got Value[syn.DeBruijn]
			allocs := testing.AllocsPerRun(100, func() {
				got, _ = lazyListValueOf[syn.DeBruijn](tc.pd)
			})
			if got != tc.want {
				t.Fatalf("lazyListValueOf = %v, want the original list", got)
			}
			if allocs != 0 {
				t.Fatalf("lazyListValueOf allocated %v times, want 0", allocs)
			}
		})
	}
}

func TestLazyDataSizingDoesNotAllocateCursors(t *testing.T) {
	one := data.PlutusData(data.NewInteger(big.NewInt(1)))
	two := data.PlutusData(data.NewInteger(big.NewInt(2)))
	items := newDataListAlloc[syn.DeBruijn]()
	consOntoSlice(&items.c, one, []data.PlutusData{two})
	pairs := newDataMapAlloc[syn.DeBruijn]()
	consOntoSlice(&pairs.c, [2]data.PlutusData{one, two}, nil)
	itemSrc, err := lazyDataItems[syn.DeBruijn](&items.v, nil)
	if err != nil {
		t.Fatal(err)
	}
	pairSrc, err := lazyDataPairs[syn.DeBruijn](&pairs.v)
	if err != nil {
		t.Fatal(err)
	}
	for name, pd := range map[string]data.PlutusData{
		"list":   newLazyList(itemSrc),
		"constr": newLazyConstr(big.NewInt(0), itemSrc),
		"map":    newLazyMap(pairSrc),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := dataExMemChecked(pd, nil); err != nil {
				t.Fatal(err)
			}
			allocs := testing.AllocsPerRun(100, func() {
				if _, err := dataExMemChecked(pd, nil); err != nil {
					t.Fatal(err)
				}
			})
			if allocs != 0 {
				t.Fatalf("lazy data sizing allocated %v times, want 0", allocs)
			}
		})
	}
}

// TestLazyDataSizingRejectsNilChildren checks that sizing a lazy container
// rejects a nil child in any position, as it does for the same child in an
// eager container, rather than skipping it.
func TestLazyDataSizingRejectsNilChildren(t *testing.T) {
	t.Parallel()
	one := data.PlutusData(data.NewInteger(big.NewInt(1)))
	constPair := func(first, second data.PlutusData) syn.IConstant {
		return &syn.ProtoPair{
			First:  &syn.Data{Inner: first},
			Second: &syn.Data{Inner: second},
		}
	}
	for name, tc := range map[string]struct {
		pairs [][2]data.PlutusData
	}{
		"nil value": {[][2]data.PlutusData{{one, nil}}},
		"nil key":   {[][2]data.PlutusData{{nil, one}}},
		"nil value after valid pair": {
			[][2]data.PlutusData{{one, one}, {one, nil}},
		},
	} {
		t.Run("map/"+name, func(t *testing.T) {
			t.Parallel()
			if _, err := dataExMemChecked(data.NewMap(tc.pairs), nil); err == nil {
				t.Fatal("eager map accepted a nil child")
			}
			pairs := newDataMapAlloc[syn.DeBruijn]()
			consOntoSlice(&pairs.c, tc.pairs[0], tc.pairs[1:])
			src, err := lazyDataPairs[syn.DeBruijn](&pairs.v)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := dataExMemChecked(newLazyMap(src), nil); err == nil {
				t.Fatal("lazy map accepted a nil child")
			}
		})
	}
	t.Run("const pairs/nil value", func(t *testing.T) {
		t.Parallel()
		var cell consCell[syn.IConstant]
		consOntoSlice(&cell, constPair(one, nil), nil)
		src := &constCellSource[[2]data.PlutusData]{
			typ:  sharedPairDataType,
			cell: &cell,
			conv: mapDataElem,
		}
		if _, err := dataExMemChecked(newLazyMap(src), nil); err == nil {
			t.Fatal("lazy constant map accepted a nil child")
		}
	})
}

// TestLazyDataSizingNested checks that sizing lazy containers nested deeper
// than the walker keeps cursors inline gives the size of the same eager data,
// from both walkers.
func TestLazyDataSizingNested(t *testing.T) {
	t.Parallel()
	one := data.PlutusData(data.NewInteger(big.NewInt(1)))
	lazy := one
	eager := one
	for range 2*lazyCursorsInline + 1 {
		items := newDataListAlloc[syn.DeBruijn]()
		consOntoSlice(&items.c, lazy, []data.PlutusData{one})
		src, err := lazyDataItems[syn.DeBruijn](&items.v, nil)
		if err != nil {
			t.Fatal(err)
		}
		lazy = newLazyList(src)
		eager = data.NewList(eager, one)
	}
	want, err := dataExMemChecked(eager, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := dataExMemChecked(lazy, nil)
	if err != nil || got != want {
		t.Fatalf("lazy size = %d, %v; want %d", got, err, want)
	}
	got, err = equalsDataMinExMemChecked(lazy, lazy, nil)
	if err != nil || got != want {
		t.Fatalf("lazy equals size = %d, %v; want %d", got, err, want)
	}
}

func nestedDataLists(depth, width int) data.PlutusData {
	if depth == 0 {
		return data.NewInteger(big.NewInt(1))
	}
	items := make([]data.PlutusData, width)
	for i := range items {
		items[i] = nestedDataLists(depth-1, width)
	}
	return data.NewList(items...)
}

// BenchmarkEagerDataSizing measures sizing of data that is not built over
// mkCons lists, which must not pay for the lazy walk.
func BenchmarkEagerDataSizing(b *testing.B) {
	nested := nestedDataLists(5, 4)
	b.Run("nested lists", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := dataExMemChecked(nested, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	small := data.NewConstr(
		0,
		data.NewInteger(big.NewInt(1)),
		data.NewList(data.NewInteger(big.NewInt(2))),
	)
	b.Run("small equals", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := equalsDataMinExMemChecked(small, small, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkLazyDataSizing(b *testing.B) {
	one := data.PlutusData(data.NewInteger(big.NewInt(1)))
	items := newDataListAlloc[syn.DeBruijn]()
	consOntoSlice(&items.c, one, []data.PlutusData{one})
	src, err := lazyDataItems[syn.DeBruijn](&items.v, nil)
	if err != nil {
		b.Fatal(err)
	}
	pd := newLazyList(src)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := dataExMemChecked(pd, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// TestConsLengthRejectsOverflow checks that a cell length that does not fit
// its int32 is refused rather than wrapped.
func TestConsLengthRejectsOverflow(t *testing.T) {
	if got := consLength(math.MaxInt32 - 1); got != math.MaxInt32 {
		t.Fatalf("consLength(MaxInt32-1) = %d, want %d", got, math.MaxInt32)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("consLength(MaxInt32) did not panic")
		}
	}()
	consLength(math.MaxInt32)
}

// TestSharedListLookupNeedsConsThisRun checks that a machine looks for shared
// list storage only once the run has built a list with mkCons, and that a
// container seen without the lookup still yields the same elements.
func TestSharedListLookupNeedsConsThisRun(t *testing.T) {
	items := newDataListAlloc[syn.DeBruijn]()
	one := data.PlutusData(data.NewInteger(big.NewInt(1)))
	consOntoSlice(&items.c, one, nil)
	src, err := lazyDataItems[syn.DeBruijn](&items.v, nil)
	if err != nil || src == nil {
		t.Fatalf("lazyDataItems = %v, %v", src, err)
	}
	constr := newLazyConstr(big.NewInt(0), src)

	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 200, testEvalContext())
	m.ExBudget = DefaultExBudget

	m.consBuilt = true
	if got := m.dataFieldsValue(constr); got != Value[syn.DeBruijn](&items.v) {
		t.Fatalf("with a cons built, dataFieldsValue = %v, want the cons list", got)
	}

	m.consBuilt = false
	got, ok := m.dataFieldsValue(constr).(*dataListValue[syn.DeBruijn])
	if !ok {
		t.Fatalf("without a cons built, dataFieldsValue = %T, want *dataListValue", got)
	}
	if len(got.items) != 1 || got.items[0] != one {
		t.Fatalf("dataFieldsValue items = %v, want [%v]", got.items, one)
	}

	// A run starts with no cons built, and mkCons records one.
	m.consBuilt = true
	if _, err := m.Run(&syn.Constant{Con: &syn.Unit{}}); err != nil {
		t.Fatal(err)
	}
	if m.consBuilt {
		t.Fatal("a run that built no cons left consBuilt set")
	}
	if _, _, err := m.mkConsFast(builtin.MkCons, m.allocConstant(&syn.Data{Inner: one}), &items.v); err != nil {
		t.Fatal(err)
	}
	if !m.consBuilt {
		t.Fatal("mkCons did not set consBuilt")
	}
}
