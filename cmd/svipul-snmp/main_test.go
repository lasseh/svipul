/*
 * svipul snmp worker tests
 *
 * Copyright (c) 2026 Lasse
 * Author(s):
 *  - Lasse
 *
 * This library is free software; you can redistribute it and/or
 * modify it under the terms of the GNU Lesser General Public
 * License as published by the Free Software Foundation; either
 * version 2.1 of the License, or (at your option) any later version.
 *
 * This library is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the GNU
 * Lesser General Public License for more details.
 *
 * You should have received a copy of the GNU Lesser General Public
 * License along with this library; if not, write to the Free Software
 * Foundation, Inc., 51 Franklin Street, Fifth Floor, Boston, MA
 * 02110-1301  USA
 */

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"sync"
	"testing"
	"time"

	sconfig "github.com/telenornms/skogul/config"
	"github.com/telenornms/svipul/omap"
)

// The example orders are the API reference next to docs/API.rst, so each
// one must parse.
func TestExampleOrders(t *testing.T) {
	dir := os.DirFS("../../docs/examples/orders")
	files, err := fs.Glob(dir, "*/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no example orders found: %v", err)
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			b, err := fs.ReadFile(dir, f)
			if err != nil {
				t.Fatal(err)
			}
			var o Order
			if err := json.Unmarshal(b, &o); err != nil {
				t.Errorf("unmarshal: %v", err)
			}
		})
	}
}

func TestOrderRejectsUnknownMode(t *testing.T) {
	var o Order
	if err := json.Unmarshal([]byte(`{"Target":"x","Mode":"bogus"}`), &o); err == nil {
		t.Error("expected an error for an unknown mode")
	}
}

// The shipped output config must load and carry the handler Engine.Init
// requires.
func TestExampleOutputConfig(t *testing.T) {
	c, err := sconfig.Path("../../docs/examples/output/")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.Handlers["svipul"] == nil {
		t.Error("example output config has no svipul handler")
	}
}

// Workers on different targets share the omap cache. Only fails reliably
// under the race detector: go test -race ./cmd/svipul-snmp/
func TestOmapCacheConcurrentTargets(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)

	const targets = 8
	e := Engine{OMap: make(map[string]map[string]*omap.OMap)}
	for i := 0; i < targets; i++ {
		e.OMap[fmt.Sprintf("hot%d", i)] = map[string]*omap.OMap{"ifName": {Timestamp: time.Now()}}
	}
	var wg sync.WaitGroup
	for i := 0; i < targets; i++ {
		wg.Add(2)
		go func(i int) { // cache hit: never reaches the nil session
			defer wg.Done()
			for n := 0; n < 200; n++ {
				if _, err := e.GetOmap(fmt.Sprintf("hot%d", i), "ifName", nil); err != nil {
					t.Error(err)
					return
				}
			}
		}(i)
		go func(i int) { // writes the outer map for another target
			defer wg.Done()
			for n := 0; n < 200; n++ {
				if err := e.ClearOmap(fmt.Sprintf("cold%d", i), ""); err != nil {
					t.Error(err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
