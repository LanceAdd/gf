// Copyright GoFrame Author(https://goframe.org). All Rights Reserved.
//
// This Source Code Form is subject to the terms of the MIT License.
// If a copy of the MIT was not distributed with this file,
// You can obtain one at https://github.com/gogf/gf.

package gi18n

import (
	"context"
	"sync"
	"testing"

	"github.com/gogf/gf/v2/test/gtest"
)

// It tests that a manager without any i18n file is marked as initialized after the
// first access, and that reset clears the initialized state again.
func Test_Manager_InitOnce_NoFiles(t *testing.T) {
	gtest.C(t, func(t *gtest.T) {
		m := New(Options{Path: "i18n-not-exist-for-init-test"})
		t.Assert(m.pathType, pathTypeNone)
		t.AssertNil(m.data)

		t.Assert(m.GetContent(context.Background(), "any-key"), "")
		t.AssertNE(m.data, nil)
		t.Assert(len(m.data), 0)

		m.reset()
		t.AssertNil(m.data)
		t.Assert(m.GetContent(context.Background(), "any-key"), "")
		t.AssertNE(m.data, nil)
	})
}

// It tests that concurrent first accesses to a manager with i18n files initialize
// the data only once and produce the expected contents.
func Test_Manager_InitOnce_Concurrent(t *testing.T) {
	gtest.C(t, func(t *gtest.T) {
		m := New(Options{Path: gtest.DataPath("i18n")})
		t.Assert(m.pathType, pathTypeNormal)

		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				<-start
				m.init(context.Background())
			})
		}
		close(start)
		wg.Wait()

		t.AssertNE(m.data, nil)
		t.Assert(m.GetContent(context.Background(), "hello"), "Hello")
	})
}

// It tests that initLocked returns directly when the manager was initialized by
// another goroutine while waiting for the write lock: the existing data is kept
// and i18n files are not loaded again.
func Test_Manager_InitLocked_AlreadyInitialized(t *testing.T) {
	gtest.C(t, func(t *gtest.T) {
		m := New(Options{Path: gtest.DataPath("i18n")})
		t.Assert(m.pathType, pathTypeNormal)
		t.AssertNil(m.data)

		m.mu.Lock()
		m.data = make(map[string]map[string]string)
		m.initLocked(context.Background())
		m.mu.Unlock()

		t.Assert(len(m.data), 0)
	})
}
