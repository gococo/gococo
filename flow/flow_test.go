package flow

import (
	"errors"
	"sync"
	"testing"
)

func TestFlowCallGraphAsyncAndErrors(t *testing.T) {
	Clear()
	SetEnabled(true)

	idA := HashFuncID("demo", "", "FuncA", 10)
	idB := HashFuncID("demo", "Svc", "FuncB", 20)
	idC := HashFuncID("demo", "", "AsyncWorker", 30)

	RegisterFuncs([]FuncMeta{
		{ID: idA, Pkg: "demo", Name: "FuncA", File: "a.go", Line: 10},
		{ID: idB, Pkg: "demo", Receiver: "Svc", Name: "FuncB", File: "b.go", Line: 20},
		{ID: idC, Pkg: "demo", Name: "AsyncWorker", File: "c.go", Line: 30},
	})

	restore := SetTestID("tc-001")
	func() {
		tsA := Enter(idA)
		defer Exit(idA, tsA)

		// Nested synchronous call A -> B returning error
		func() {
			tsB := Enter(idB)
			defer Exit(idB, tsB)
			_ = CheckError(idB, nil)
			_ = CheckError(idB, errors.New("db timeout"))
		}()

		// Cross-goroutine call A -> C (async)
		var wg sync.WaitGroup
		wg.Add(1)
		go GoWrap(func() {
			defer wg.Done()
			tsC := Enter(idC)
			defer Exit(idC, tsC)
		})()
		wg.Wait()
	}()
	restore()

	snap := GetSnapshot("tc-001")
	if len(snap.Edges) != 3 {
		t.Fatalf("expected 3 edges (<root>->A, A->B, A->C async), got %d: %+v", len(snap.Edges), snap.Edges)
	}

	foundSync := false
	foundAsync := false
	for _, e := range snap.Edges {
		if e.CallerID == idA && e.CalleeID == idB && !e.Async && e.Count == 1 {
			foundSync = true
		}
		if e.CallerID == idA && e.CalleeID == idC && e.Async && e.Count == 1 {
			foundAsync = true
		}
	}
	if !foundSync {
		t.Fatalf("missing sync edge A->B in %+v", snap.Edges)
	}
	if !foundAsync {
		t.Fatalf("missing async edge A->C in %+v", snap.Edges)
	}

	if len(snap.Errors) != 1 || snap.Errors[0].FuncID != idB || snap.Errors[0].Error != "db timeout" {
		t.Fatalf("expected 1 error from FuncB, got %+v", snap.Errors)
	}

	// Verify isolation: querying another testID returns empty
	other := GetSnapshot("tc-other")
	if len(other.Edges) != 0 || len(other.Errors) != 0 {
		t.Fatalf("expected empty snapshot for tc-other, got %+v", other)
	}

	// Verify SetEnabled(false) suppresses recording
	SetEnabled(false)
	Clear()
	ts := Enter(idA)
	Exit(idA, ts)
	if len(GetSnapshot("").Edges) != 0 {
		t.Fatalf("expected no edges when disabled")
	}
	SetEnabled(true)
}
