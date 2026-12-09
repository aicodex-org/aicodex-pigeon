package sessions

import (
	"os"

	"golang.org/x/sys/windows"

	"github.com/yetone/magpie/internal/appdir"
)

const crossDeviceErr = windows.ERROR_NOT_SAME_DEVICE

func copySymlink(target, to string, fi os.FileInfo) error {
	return appdir.CopySymlink(target, to, fi)
}
