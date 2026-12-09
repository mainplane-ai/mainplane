package harness

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func stampOf(f *os.File) (stamp, error) {
	h := windows.Handle(f.Fd())
	var d windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &d); err != nil {
		return stamp{}, err
	}
	var b struct { // FILE_BASIC_INFO
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		Attributes, _                                           uint32
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b))); err != nil {
		return stamp{}, err
	}
	return stamp{Size: int64(d.FileSizeHigh)<<32 | int64(d.FileSizeLow), Mtime: b.LastWriteTime, Ctime: b.ChangeTime, Ino: uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow)}, nil
}
