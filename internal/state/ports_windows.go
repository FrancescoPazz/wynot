package state

import (
	"syscall"
	"unsafe"
)

var tcpTable = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// listening asks Windows directly, because the output of netstat is translated.
func listening(set map[int]bool) {
	const listeners = 3 // TCP_TABLE_OWNER_PID_LISTENER
	for _, t := range []struct{ family, row, port int }{
		{syscall.AF_INET, 6, 2},   // MIB_TCPROW_OWNER_PID, in numbers of 32 bits
		{syscall.AF_INET6, 14, 5}, // MIB_TCP6ROW_OWNER_PID
	} {
		buf := make([]uint32, 4096)
		for range 5 { // the table can grow while we make room for it
			size := uint32(len(buf) * 4)
			r, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(t.family), listeners, 0)
			if syscall.Errno(r) == syscall.ERROR_INSUFFICIENT_BUFFER {
				buf = make([]uint32, size/4+1024)
				continue
			}
			if r == 0 {
				for i := range int(buf[0]) {
					p := buf[1+i*t.row+t.port] // the port is in the first two bytes, high one first
					set[int(p&0xff)<<8|int(p>>8&0xff)] = true
				}
			}
			break
		}
	}
}
