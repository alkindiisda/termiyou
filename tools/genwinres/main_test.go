package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"testing"
)

// lookup walks the resource tree in the .rsrc section data and returns the
// data entry (RVA before relocation, size) for type/id.
func lookup(t *testing.T, sec []byte, typ, id uint16) (rva, size uint32) {
	t.Helper()
	u16 := func(o uint32) uint16 { return binary.LittleEndian.Uint16(sec[o:]) }
	u32 := func(o uint32) uint32 { return binary.LittleEndian.Uint32(sec[o:]) }
	find := func(dir uint32, want uint32) uint32 {
		n := uint32(u16(dir+12)) + uint32(u16(dir+14))
		for i := uint32(0); i < n; i++ {
			e := dir + 16 + 8*i
			if u32(e) == want {
				return u32(e + 4)
			}
		}
		t.Fatalf("entry %d not found in directory at %d", want, dir)
		return 0
	}
	const subdir = 0x80000000
	td := find(0, uint32(typ))
	if td&subdir == 0 {
		t.Fatal("type entry must point to a directory")
	}
	nd := find(td&^subdir, uint32(id))
	if nd&subdir == 0 {
		t.Fatal("name entry must point to a directory")
	}
	de := find(nd&^subdir, 0)
	if de&subdir != 0 {
		t.Fatal("language entry must point to data")
	}
	return u32(de), u32(de + 4)
}

func TestCOFF(t *testing.T) {
	icon1 := []byte("first icon data") // 15 bytes, needs padding
	icon2 := bytes.Repeat([]byte{7}, 64)
	manifest := []byte("<assembly/>")
	group := []byte{0, 0, 1, 0, 2, 0}
	rs := []res{
		{rtManifest, 1, manifest},
		{rtIcon, 2, icon2},
		{rtGroupIcon, 1, group},
		{rtIcon, 1, icon1},
	}
	for _, arch := range []struct{ machine, reloc uint16 }{{0x8664, 3}, {0xAA64, 2}} {
		obj := coff(append([]res(nil), rs...), arch.machine, arch.reloc)
		f, err := pe.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatalf("machine %#x: not a valid COFF object: %v", arch.machine, err)
		}
		if f.Machine != arch.machine {
			t.Fatalf("machine %#x, want %#x", f.Machine, arch.machine)
		}
		if len(f.Sections) != 1 || f.Sections[0].Name != ".rsrc" {
			t.Fatalf("want one .rsrc section, got %v", f.Sections)
		}
		s := f.Sections[0]
		if s.Characteristics != 0x40000040 {
			t.Fatalf("section flags %#x", s.Characteristics)
		}
		if len(s.Relocs) != len(rs) {
			t.Fatalf("%d relocations, want one per resource (%d)", len(s.Relocs), len(rs))
		}
		for _, r := range s.Relocs {
			if r.Type != arch.reloc || r.SymbolTableIndex != 0 {
				t.Fatalf("relocation %+v", r)
			}
		}
		if len(f.Symbols) != 1 || f.Symbols[0].Name != ".rsrc" || f.Symbols[0].StorageClass != 3 {
			t.Fatalf("symbols %+v", f.Symbols)
		}
		sec, err := s.Data()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []struct {
			typ, id uint16
			data    []byte
		}{{rtIcon, 1, icon1}, {rtIcon, 2, icon2}, {rtGroupIcon, 1, group}, {rtManifest, 1, manifest}} {
			rva, size := lookup(t, sec, want.typ, want.id)
			if rva%4 != 0 {
				t.Errorf("type %d id %d: data at %d is not 4-byte aligned", want.typ, want.id, rva)
			}
			if int(size) != len(want.data) || int(rva+size) > len(sec) || !bytes.Equal(sec[rva:rva+size], want.data) {
				t.Errorf("type %d id %d: data mismatch at %d size %d", want.typ, want.id, rva, size)
			}
		}
	}
}
