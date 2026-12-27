package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

var (
	ncrypt     = syscall.NewLazyDLL("ncrypt.dll")
	nOpenProv  = ncrypt.NewProc("NCryptOpenStorageProvider")
	nOpenKey   = ncrypt.NewProc("NCryptOpenKey")
	nCreateKey = ncrypt.NewProc("NCryptCreatePersistedKey")
	nFinalize  = ncrypt.NewProc("NCryptFinalizeKey")
	nExport    = ncrypt.NewProc("NCryptExportKey")
	nSign      = ncrypt.NewProc("NCryptSignHash")
	nDelete    = ncrypt.NewProc("NCryptDeleteKey")
)

// texts keeps every string we hand to Windows, so its memory is never cleaned up while Windows still reads it.
var texts sync.Map

func u16(s string) *uint16 {
	if p, ok := texts.Load(s); ok {
		return p.(*uint16)
	}
	p, _ := syscall.UTF16PtrFromString(s)
	got, _ := texts.LoadOrStore(s, p)
	return got.(*uint16)
}
func ptr(s string) uintptr { return uintptr(unsafe.Pointer(u16(s))) }

// chipKey is made inside the computer's security chip when it has one. The secret half can never be copied out.
type chipKey struct {
	h      uintptr
	public string
	inChip bool
}

const (
	chip = "Microsoft Platform Crypto Provider"
	soft = "Microsoft Software Key Storage Provider"
)

// openKey finds this device's key for a link, or makes one when create is set.
func openKey(link string, create bool) (*chipKey, error) {
	name := "glass-link-" + link
	for _, provider := range []string{chip, soft} {
		var prov, h uintptr
		if r, _, _ := nOpenProv.Call(uintptr(unsafe.Pointer(&prov)), ptr(provider), 0); r != 0 {
			continue
		}
		if r, _, _ := nOpenKey.Call(prov, uintptr(unsafe.Pointer(&h)), ptr(name), 0, 0); r == 0 {
			return finish(h, provider)
		}
	}
	if !create {
		return nil, errors.New("no key")
	}
	for _, provider := range []string{chip, soft} {
		var prov, h uintptr
		if r, _, _ := nOpenProv.Call(uintptr(unsafe.Pointer(&prov)), ptr(provider), 0); r != 0 {
			continue
		}
		if r, _, _ := nCreateKey.Call(prov, uintptr(unsafe.Pointer(&h)), ptr("ECDSA_P256"), ptr(name), 0, 0); r != 0 {
			continue
		}
		if r, _, _ := nFinalize.Call(h, 0); r != 0 {
			continue
		}
		return finish(h, provider)
	}
	return nil, errors.New("This computer could not make a device key.")
}

func finish(h uintptr, provider string) (*chipKey, error) {
	var b [72]byte // 4 magic, 4 length, 32 X, 32 Y
	var n uint32
	if r, _, _ := nExport.Call(h, 0, ptr("ECCPUBLICBLOB"), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)), 0); r != 0 || n != 72 {
		return nil, fmt.Errorf("Could not read the device key (%x).", r)
	}
	return &chipKey{h: h, public: b64(append([]byte{4}, b[8:]...)), inChip: provider == chip}, nil
}

func (k *chipKey) Public() string { return k.public }
func (k *chipKey) Sign(text string) (string, error) {
	d := sha256.Sum256([]byte(text))
	var s [64]byte
	var n uint32
	if r, _, _ := nSign.Call(k.h, 0, uintptr(unsafe.Pointer(&d[0])), 32, uintptr(unsafe.Pointer(&s[0])), 64, uintptr(unsafe.Pointer(&n)), 0); r != 0 || n != 64 {
		return "", fmt.Errorf("The device key could not sign (%x).", r)
	}
	return b64(s[:]), nil
}

// forget removes a key whose code was refused, so it does not pile up.
func (k *chipKey) forget() { nDelete.Call(k.h, 0) }
