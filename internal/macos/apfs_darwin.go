//go:build darwin

package macos

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>

typedef struct {
	unsigned long long total_bytes;
	unsigned long long available_bytes;
	unsigned long long important_bytes;
	int ok;
} macdr_apfs_cap_t;

static macdr_apfs_cap_t macdr_query_apfs_capacity(const char *cpath) {
	macdr_apfs_cap_t out = {0, 0, 0, 0};
	@autoreleasepool {
		NSString *path = [NSString stringWithUTF8String:cpath];
		if (path == nil) {
			return out;
		}
		NSURL *url = [NSURL fileURLWithPath:path];
		NSError *err = nil;
		NSArray<NSURLResourceKey> *keys = @[
			NSURLVolumeTotalCapacityKey,
			NSURLVolumeAvailableCapacityKey,
			NSURLVolumeAvailableCapacityForImportantUsageKey,
		];
		NSDictionary<NSURLResourceKey, id> *vals = [url resourceValuesForKeys:keys error:&err];
		if (err != nil || vals == nil) {
			return out;
		}
		NSNumber *tot = vals[NSURLVolumeTotalCapacityKey];
		NSNumber *avail = vals[NSURLVolumeAvailableCapacityKey];
		NSNumber *imp = vals[NSURLVolumeAvailableCapacityForImportantUsageKey];
		if (tot != nil) out.total_bytes = [tot unsignedLongLongValue];
		if (avail != nil) out.available_bytes = [avail unsignedLongLongValue];
		if (imp != nil) out.important_bytes = [imp unsignedLongLongValue];
		out.ok = (tot != nil && avail != nil) ? 1 : 0;
	}
	return out;
}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

func queryAPFSCapacityNative(mountPath string) (VolumeMetrics, error) {
	cpath := C.CString(mountPath)
	defer C.free(unsafe.Pointer(cpath))

	raw := C.macdr_query_apfs_capacity(cpath)
	if raw.ok == 0 {
		return VolumeMetrics{}, fmt.Errorf("Foundation volume capacity query failed for %s", mountPath)
	}
	return ComputeVolumeMetrics(mountPath, uint64(raw.total_bytes), uint64(raw.available_bytes), uint64(raw.important_bytes)), nil
}
