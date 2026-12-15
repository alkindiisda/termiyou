// Command genwinres packs the desktop app's icon and manifest into Windows
// resource object files (.syso) that the Go linker picks up automatically.
//
//	go run ./tools/genwinres -dir cmd/termiyou-desktop
//
// It reads dir/winres/icon-*.png and dir/winres/app.manifest and writes
// dir/rsrc_windows_amd64.syso and dir/rsrc_windows_arm64.syso. Standard
// library only.
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
)

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtManifest  = 24
)

type res struct {
	typ, id uint16
	data    []byte
}

func main() {
	dir := flag.String("dir", "cmd/termiyou-desktop", "package directory")
	flag.Parse()
	if err := run(*dir, os.Stdout); err != nil {
		log.Fatal(err)
	}
}

// run generates the .syso files for the package directory dir, reporting each
// written file on stdout.
func run(dir string, stdout io.Writer) error {
	src := filepath.Join(dir, "winres")

	pngs, err := filepath.Glob(filepath.Join(src, "icon-*.png"))
	if err != nil || len(pngs) == 0 {
		return fmt.Errorf("no icon-*.png in %s", src)
	}
	manifest, err := os.ReadFile(filepath.Join(src, "app.manifest"))
	if err != nil {
		return err
	}

	type icon struct {
		w, h int
		data []byte
	}
	var icons []icon
	for _, p := range pngs {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("%s: %v", p, err)
		}
		icons = append(icons, icon{cfg.Width, cfg.Height, b})
	}
	sort.Slice(icons, func(i, j int) bool { return icons[i].w < icons[j].w })

	var rs []res
	grp := new(bytes.Buffer)
	binary.Write(grp, binary.LittleEndian, [3]uint16{0, 1, uint16(len(icons))})
	for i, ic := range icons {
		id := uint16(i + 1)
		rs = append(rs, res{rtIcon, id, ic.data})
		dim := func(n int) byte {
			if n >= 256 {
				return 0
			}
			return byte(n)
		}
		grp.Write([]byte{dim(ic.w), dim(ic.h), 0, 0})
		binary.Write(grp, binary.LittleEndian, struct {
			Planes, Bits uint16
			Size         uint32
			ID           uint16
		}{1, 32, uint32(len(ic.data)), id})
	}
	// Group icon id 1 is what the window code loads and what Explorer shows.
	rs = append(rs, res{rtGroupIcon, 1, grp.Bytes()}, res{rtManifest, 1, manifest})

	for goarch, machine := range map[string]struct{ m, reloc uint16 }{
		"amd64": {0x8664, 3}, // IMAGE_REL_AMD64_ADDR32NB
		"arm64": {0xAA64, 2}, // IMAGE_REL_ARM64_ADDR32NB
	} {
		out := filepath.Join(dir, fmt.Sprintf("rsrc_windows_%s.syso", goarch))
		if err := os.WriteFile(out, coff(rs, machine.m, machine.reloc), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "wrote", out)
	}
	return nil
}

// coff builds a COFF object with one .rsrc section holding the resource tree
// type -> name(id) -> language(0) -> data.
func coff(rs []res, machine, relocType uint16) []byte {
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].typ != rs[j].typ {
			return rs[i].typ < rs[j].typ
		}
		return rs[i].id < rs[j].id
	})
	var types []uint16
	names := map[uint16][]res{}
	for _, r := range rs {
		if len(names[r.typ]) == 0 {
			types = append(types, r.typ)
		}
		names[r.typ] = append(names[r.typ], r)
	}

	// Layout: root dir, then per type (type dir, then its name dirs), then
	// the data entries, then the raw data.
	dirSize := func(n int) int { return 16 + 8*n }
	off := dirSize(len(types))
	typeOff := map[uint16]int{}
	nameOff := map[*res]int{}
	for _, t := range types {
		typeOff[t] = off
		off += dirSize(len(names[t]))
		for i := range names[t] {
			nameOff[&names[t][i]] = off
			off += dirSize(1)
		}
	}
	entryOff := map[*res]int{}
	for _, t := range types {
		for i := range names[t] {
			entryOff[&names[t][i]] = off
			off += 16
		}
	}

	sec := new(bytes.Buffer)
	le := func(v any) { binary.Write(sec, binary.LittleEndian, v) }
	hdr := func(n int) {
		le(uint32(0)) // characteristics
		le(uint32(0)) // timestamp
		le(uint16(0)) // major
		le(uint16(0)) // minor
		le(uint16(0)) // named entries
		le(uint16(n)) // id entries
	}
	const subdir = 0x80000000

	hdr(len(types))
	for _, t := range types {
		le(uint32(t))
		le(uint32(typeOff[t]) | subdir)
	}
	for _, t := range types {
		hdr(len(names[t]))
		for i := range names[t] {
			le(uint32(names[t][i].id))
			le(uint32(nameOff[&names[t][i]]) | subdir)
		}
		for i := range names[t] {
			hdr(1)
			le(uint32(0)) // language neutral
			le(uint32(entryOff[&names[t][i]]))
		}
	}

	// Data entries, then raw data. Raw data is 4-byte aligned.
	// off already points past the data entries, which is where raw data starts.
	var relocs []uint32
	cur := off
	for _, t := range types {
		for _, r := range names[t] {
			relocs = append(relocs, uint32(sec.Len()))
			le(uint32(cur)) // RVA, fixed up by the relocation
			le(uint32(len(r.data)))
			le(uint32(0)) // code page
			le(uint32(0))
			cur += (len(r.data) + 3) &^ 3
		}
	}
	for _, t := range types {
		for _, r := range names[t] {
			sec.Write(r.data)
			sec.Write(make([]byte, (4-len(r.data)%4)%4))
		}
	}

	var f bytes.Buffer
	w := func(v any) { binary.Write(&f, binary.LittleEndian, v) }
	const fileHdr, secHdr = 20, 40
	rawPtr := fileHdr + secHdr
	relocPtr := rawPtr + sec.Len()
	symPtr := relocPtr + 10*len(relocs)

	w(machine)
	w(uint16(1))
	w(uint32(0))
	w(uint32(symPtr))
	w(uint32(1))
	w(uint16(0))
	w(uint16(0))

	f.Write([]byte(".rsrc\x00\x00\x00"))
	w(uint32(0)) // virtual size
	w(uint32(0)) // virtual address
	w(uint32(sec.Len()))
	w(uint32(rawPtr))
	w(uint32(relocPtr))
	w(uint32(0))
	w(uint16(len(relocs)))
	w(uint16(0))
	w(uint32(0x40000040)) // initialized data, readable

	f.Write(sec.Bytes())
	for _, r := range relocs {
		w(r)
		w(uint32(0)) // symbol 0 is the .rsrc section
		w(relocType)
	}
	// Symbol table: one static symbol for the section, then an empty string table.
	f.Write([]byte(".rsrc\x00\x00\x00"))
	w(uint32(0))
	w(int16(1))
	w(uint16(0))
	w(uint8(3))
	w(uint8(0))
	w(uint32(4))
	return f.Bytes()
}
