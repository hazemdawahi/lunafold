package diskimage

import (
	"errors"
	"reflect"
	"testing"
)

// An error of a disk that is not there any more is none.
func TestLetGoOfADiskThatIsGone(t *testing.T) {
	calls := 0
	if err := LetGo(t.TempDir(), func() error { calls++; return errors.New("not attached") }); err != nil || calls != 1 {
		t.Errorf("%d calls: %v", calls, err)
	}
}

// The words of `hdiutil info` on macOS 26, with an APFS image, one of Xcode's, and one whose disk left its folder.
func TestAttachedImages(t *testing.T) {
	const said = `framework       : 671.140.2
driver          : 671.140.2
================================================
image-path      : /private/tmp/T: 1/disk.sparseimage
image-type      : sparse disk image
system-image    : false
/dev/disk4	GUID_partition_scheme	
/dev/disk4s1	Apple_APFS	
/dev/disk5	EF57347C-0000-11AA-AA11-00306543ECAC	
/dev/disk5s1	41504653-0000-11AA-AA11-00306543ECAC	/private/tmp/T: 1/my disk
================================================
image-path      : /System/Library/AssetsV2/iOS.dmg
/dev/disk6	GUID_partition_scheme	
/dev/disk7s1	41504653-0000-11AA-AA11-00306543ECAC	/Library/Developer/CoreSimulator/Volumes/iOS
================================================
image-path      : /private/tmp/T2/disk.sparseimage
/dev/disk8	GUID_partition_scheme	
`
	want := []image{
		{"/private/tmp/T: 1/disk.sparseimage", []string{"/dev/disk4", "/dev/disk4s1", "/dev/disk5", "/dev/disk5s1"}, []string{"/private/tmp/T: 1/my disk"}},
		{"/System/Library/AssetsV2/iOS.dmg", []string{"/dev/disk6", "/dev/disk7s1"}, []string{"/Library/Developer/CoreSimulator/Volumes/iOS"}},
		{"/private/tmp/T2/disk.sparseimage", []string{"/dev/disk8"}, nil},
	}
	if got := attached(said); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}
