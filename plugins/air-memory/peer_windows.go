package main

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/windows"
)

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func processImage(pid int) string {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if e != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func clientProcess(client, port, parent int, mcp bool) int {
	// TCP_TABLE_OWNER_PID_CONNECTIONS, IPv4. Port fields are network order.
	size := uint32(32768)
	for range 3 {
		if size > 16<<20 {
			return 0
		}
		b := make([]byte, size)
		rc, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, 4, 0)
		if rc == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if rc != 0 || len(b) < 4 {
			return 0
		}
		n := binary.LittleEndian.Uint32(b)
		b = b[4:]
		for ; n > 0 && len(b) >= 24; n-- {
			if binary.LittleEndian.Uint32(b) == 5 && binary.BigEndian.Uint32(b[4:]) == 0x7f000001 &&
				binary.BigEndian.Uint32(b[12:]) == 0x7f000001 && int(binary.BigEndian.Uint16(b[8:])) == client && int(binary.BigEndian.Uint16(b[16:])) == port {
				return int(binary.LittleEndian.Uint32(b[20:]))
			}
			b = b[24:]
		}
		return 0
	}
	return 0
}
