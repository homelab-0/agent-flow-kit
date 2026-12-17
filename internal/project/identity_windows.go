package project

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func gitIdentity(path string) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var st windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &st) != nil || st.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || st.CreationTime == (windows.Filetime{}) {
		return ""
	}
	id := fmt.Sprintf("windows:%d:%d:%d:%d", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, st.CreationTime.Nanoseconds())
	if st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		id += fmt.Sprintf(":%d", st.LastWriteTime.Nanoseconds())
	}
	return digest(id)
}
