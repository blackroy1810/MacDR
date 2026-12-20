//go:build darwin

package safety

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation

#import <Foundation/Foundation.h>
#include <stdlib.h>

static char *macdr_trash_item(const char *cpath, char **out_err) {
	@autoreleasepool {
		NSString *path = [NSString stringWithUTF8String:cpath];
		if (!path) {
			if (out_err) {
				*out_err = strdup("invalid UTF-8 path");
			}
			return NULL;
		}
		NSURL *srcURL = [NSURL fileURLWithPath:path];
		NSURL *resultURL = nil;
		NSError *err = nil;
		BOOL ok = [[NSFileManager defaultManager] trashItemAtURL:srcURL resultingItemURL:&resultURL error:&err];
		if (!ok || !resultURL) {
			if (out_err) {
				const char *msg = err ? [[err localizedDescription] UTF8String] : "trashItemAtURL failed";
				*out_err = strdup(msg ? msg : "trashItemAtURL failed");
			}
			return NULL;
		}
		const char *dst = [[resultURL path] UTF8String];
		if (!dst) {
			if (out_err) {
				*out_err = strdup("failed to convert trashed URL path");
			}
			return NULL;
		}
		return strdup(dst);
	}
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

func trashItemNative(clean string) (string, error) {
	cpath := C.CString(clean)
	defer C.free(unsafe.Pointer(cpath))

	var cerr *C.char
	cdst := C.macdr_trash_item(cpath, &cerr)
	if cerr != nil {
		msg := C.GoString(cerr)
		C.free(unsafe.Pointer(cerr))
		return "", errors.New(msg)
	}
	if cdst == nil {
		return "", errors.New("native trash returned empty path")
	}
	dst := C.GoString(cdst)
	C.free(unsafe.Pointer(cdst))
	return dst, nil
}
