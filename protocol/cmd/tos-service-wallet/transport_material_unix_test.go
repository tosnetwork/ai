//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"
)

type transportOwnedInfo struct {
	os.FileInfo
	stat syscall.Stat_t
}

func (i transportOwnedInfo) Sys() any { return &i.stat }

func TestTransportMaterialRefusesForeignOwnedAncestors(t *testing.T) {
	dir := privateMaterialDir(t)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("missing ownership metadata")
	}
	owned := transportOwnedInfo{info, *stat}
	if !trustedTransportAncestor(owned) {
		t.Fatal("current owner refused")
	}
	owned.stat.Uid = 0
	if !trustedTransportAncestor(owned) {
		t.Fatal("root owner refused")
	}
	foreign := uint32(12345)
	if uint32(os.Geteuid()) == foreign {
		foreign = 12346
	}
	owned.stat.Uid = foreign
	if trustedTransportAncestor(owned) {
		t.Fatal("foreign owner can replace a mode-0755 ancestor")
	}
}
