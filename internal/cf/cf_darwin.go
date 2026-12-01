// Package cf is a small binding to CoreFoundation, and a loader for the other
// frameworks sigsocks calls, using purego instead of cgo. CoreFoundation
// objects are plain uintptr values; the caller releases the ones it owns.
package cf

import (
	"unsafe"

	"github.com/ebitengine/purego"
)

// Encoding of CFStrings sigsocks passes and reads: kCFStringEncodingUTF8.
const encodingUTF8 = 0x08000100

// Frameworks are opened by path; dyld serves them from its shared cache even
// though the files aren't on disk.
const coreFoundationPath = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"

var (
	// Release is CFRelease.
	Release func(v uintptr)
	// GetTypeID is CFGetTypeID.
	GetTypeID func(v uintptr) uint

	// StringTypeID and the like are CFStringGetTypeID, etc.
	StringTypeID     func() uint
	DictionaryTypeID func() uint
	ArrayTypeID      func() uint
	URLTypeID        func() uint

	// DictionaryGetValue is CFDictionaryGetValue.
	DictionaryGetValue func(dict, key uintptr) uintptr
	// DictionaryGetCount is CFDictionaryGetCount.
	DictionaryGetCount func(dict uintptr) int
	// DictionaryGetKeysAndValues is CFDictionaryGetKeysAndValues.
	DictionaryGetKeysAndValues func(dict uintptr, keys, values *uintptr)
	// ArrayGetCount is CFArrayGetCount.
	ArrayGetCount func(array uintptr) int
	// ArrayGetValueAtIndex is CFArrayGetValueAtIndex.
	ArrayGetValueAtIndex func(array uintptr, i int) uintptr
	// ErrorCopyUserInfo is CFErrorCopyUserInfo.
	ErrorCopyUserInfo func(err uintptr) uintptr
	// ErrorCopyDescription is CFErrorCopyDescription.
	ErrorCopyDescription func(err uintptr) uintptr

	stringCreate     func(alloc uintptr, cstr *byte, enc uint32) uintptr
	stringGetCString func(s uintptr, buf *byte, size int, enc uint32) uint8
	stringGetLength  func(s uintptr) int
	stringMaxSize    func(length int, enc uint32) int
	stringCompare    func(a, b uintptr, flags uint) int
	dataCreate       func(alloc uintptr, b *byte, n int) uintptr
	dictionaryCreate func(alloc uintptr, keys, values *uintptr, n int, keyCB, valueCB uintptr) uintptr
	arrayCreate      func(alloc uintptr, values *uintptr, n int, cb uintptr) uintptr
	urlGetFSRep      func(url uintptr, resolve uint8, buf *byte, max int) uint8

	// The callback tables CFDictionaryCreate and CFArrayCreate take: the
	// addresses of kCFTypeDictionaryKeyCallBacks and the like.
	typeDictionaryKeyCallBacks   uintptr
	typeDictionaryValueCallBacks uintptr
	typeArrayCallBacks           uintptr
)

func init() {
	h := Open(coreFoundationPath)
	for fn, name := range map[any]string{
		&Release:                    "CFRelease",
		&GetTypeID:                  "CFGetTypeID",
		&StringTypeID:               "CFStringGetTypeID",
		&DictionaryTypeID:           "CFDictionaryGetTypeID",
		&ArrayTypeID:                "CFArrayGetTypeID",
		&URLTypeID:                  "CFURLGetTypeID",
		&DictionaryGetValue:         "CFDictionaryGetValue",
		&DictionaryGetCount:         "CFDictionaryGetCount",
		&DictionaryGetKeysAndValues: "CFDictionaryGetKeysAndValues",
		&ArrayGetCount:              "CFArrayGetCount",
		&ArrayGetValueAtIndex:       "CFArrayGetValueAtIndex",
		&ErrorCopyUserInfo:          "CFErrorCopyUserInfo",
		&ErrorCopyDescription:       "CFErrorCopyDescription",
		&stringCreate:               "CFStringCreateWithCString",
		&stringGetCString:           "CFStringGetCString",
		&stringGetLength:            "CFStringGetLength",
		&stringMaxSize:              "CFStringGetMaximumSizeForEncoding",
		&stringCompare:              "CFStringCompare",
		&dataCreate:                 "CFDataCreate",
		&dictionaryCreate:           "CFDictionaryCreate",
		&arrayCreate:                "CFArrayCreate",
		&urlGetFSRep:                "CFURLGetFileSystemRepresentation",
	} {
		purego.RegisterLibFunc(fn, h, name)
	}
	typeDictionaryKeyCallBacks = Addr(h, "kCFTypeDictionaryKeyCallBacks")
	typeDictionaryValueCallBacks = Addr(h, "kCFTypeDictionaryValueCallBacks")
	typeArrayCallBacks = Addr(h, "kCFTypeArrayCallBacks")
}

// Open loads the library at path and returns its handle. It panics if the
// library can't be loaded, which on macOS means the system is broken.
func Open(path string) uintptr {
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic("sigsocks: " + err.Error())
	}
	return h
}

// Addr returns the address of the symbol name in the library h.
func Addr(h uintptr, name string) uintptr {
	p, err := purego.Dlsym(h, name)
	if err != nil {
		panic("sigsocks: " + err.Error())
	}
	return p
}

// Const returns the value of the pointer-sized global name in the library h,
// such as a CFStringRef constant (kSecCodeInfoIdentifier and the like).
func Const(h uintptr, name string) uintptr {
	addr := Addr(h, name)
	return **(**uintptr)(unsafe.Pointer(&addr))
}

// cstr is s as a NUL-terminated C string.
func cstr(s string) *byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return &b[0]
}

// NewString returns a new CFString holding s, or 0. The caller releases it.
func NewString(s string) uintptr {
	return stringCreate(0, cstr(s), encodingUTF8)
}

// IsString reports whether v is a CFString.
func IsString(v uintptr) bool { return v != 0 && GetTypeID(v) == StringTypeID() }

// IsDictionary reports whether v is a CFDictionary.
func IsDictionary(v uintptr) bool { return v != 0 && GetTypeID(v) == DictionaryTypeID() }

// IsArray reports whether v is a CFArray.
func IsArray(v uintptr) bool { return v != 0 && GetTypeID(v) == ArrayTypeID() }

// GoString returns v as a Go string, or "" if v isn't a CFString.
func GoString(v uintptr) string {
	if !IsString(v) {
		return ""
	}
	buf := make([]byte, stringMaxSize(stringGetLength(v), encodingUTF8)+1)
	if stringGetCString(v, &buf[0], len(buf), encodingUTF8) == 0 {
		return ""
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

// StringsEqual reports whether the CFStrings a and b are equal.
func StringsEqual(a, b uintptr) bool { return stringCompare(a, b, 0) == 0 }

// NewData returns a new CFData holding a copy of b. The caller releases it.
func NewData(b []byte) uintptr {
	if len(b) == 0 {
		return dataCreate(0, nil, 0)
	}
	return dataCreate(0, &b[0], len(b))
}

// NewDictionary returns a new CFDictionary of keys[i] to values[i], whose
// keys and values it retains. The caller releases it.
func NewDictionary(keys, values []uintptr) uintptr {
	return dictionaryCreate(0, &keys[0], &values[0], len(keys), typeDictionaryKeyCallBacks, typeDictionaryValueCallBacks)
}

// NewArray returns a new CFArray of values, which it retains. The caller
// releases it.
func NewArray(values []uintptr) uintptr {
	return arrayCreate(0, &values[0], len(values), typeArrayCallBacks)
}

// FileSystemPath returns the path of the CFURL v, or "".
func FileSystemPath(v uintptr) string {
	if v == 0 || GetTypeID(v) != URLTypeID() {
		return ""
	}
	buf := make([]byte, 4096)
	if urlGetFSRep(v, 1, &buf[0], len(buf)) == 0 {
		return ""
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return ""
}
