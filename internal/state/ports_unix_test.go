//go:build unix

package state

import "testing"

func TestPortParsers(t *testing.T) {
	set := map[int]bool{}
	parseProcNet("  sl  local_address rem_address   st\n   0: 0100007F:1538 00000000:0000 0A 0\n   1: 0100007F:1F90 0100007F:0001 01 0\n", set)
	if len(set) != 1 || !set[5432] {
		t.Fatalf("proc: %v", set)
	}
	set = map[int]bool{}
	parseNetstat("Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)\ntcp4       0      0  127.0.0.1.5432         *.*                    LISTEN\ntcp6       0      0  *.3000                 *.*                    LISTEN\ntcp4       0      0  10.0.0.2.51234    1.1.1.1.443    ESTABLISHED\n", set)
	if len(set) != 2 || !set[5432] || !set[3000] {
		t.Fatalf("netstat: %v", set)
	}
}
