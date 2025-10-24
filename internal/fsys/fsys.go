package fsys

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	BlockSize                 = 256
	MagicString               = "FS\x00\x00\x00\x01" // 8 bytes when padded
	BPTPointersPerEntry       = 8
	BPTDataPointersPerEntry   = 7 // last pointer chains to another BPT entry index
	InvalidIndex       uint32 = 0xFFFFFFFF
)

// Disk holds the in-memory disk image
// Data length must always be a multiple of BlockSize.
type Disk struct {
	Data []byte
}

func NewDisk(numBlocks uint32) *Disk {
	return &Disk{Data: make([]byte, int(numBlocks)*BlockSize)}
}

func (d *Disk) NumBlocks() uint32 { return uint32(len(d.Data) / BlockSize) }

func (d *Disk) SaveToFile(path string) error {
	return os.WriteFile(path, d.Data, 0644)
}

func LoadFromFile(path string) (*Disk, error) {
	b, err := os.ReadFile(path)
	if err != nil { return nil, err }
	if len(b)%BlockSize != 0 { return nil, fmt.Errorf("image size not multiple of %d", BlockSize) }
	return &Disk{Data: b}, nil
}

// ---------------- On-disk layout ----------------

// We manually pack the superblock into block 0 (256 bytes total)
// to avoid Go struct padding issues.

type superblock struct {
	// fixed header
	Magic              [8]byte
	Version           uint32
	BlockSize         uint32
	NumBlocks         uint32
	// regions (block indices)
	FNTStart          uint32
	FNTEntrySize      uint32 // bytes (64)
	FNTEntries        uint32
	DABPTStart        uint32
	DABPTEntrySize    uint32 // bytes (64)
	DABPTEntries      uint32
	BPTStart          uint32
	BPTEntriesPerBlock uint32 // 8
	BPTEntries        uint32
	DataStart         uint32
	FreeBitmapStart   uint32
	FreeBitmapBlocks  uint32
	BPTBitmapStart    uint32
	BPTBitmapBlocks   uint32
}

func (sb *superblock) pack() []byte {
	buf := make([]byte, BlockSize)
	copy(buf[0:8], sb.Magic[:])
	o := 8
	put32 := func(v uint32) { binary.LittleEndian.PutUint32(buf[o:o+4], v); o += 4 }
	put32(sb.Version)
	put32(sb.BlockSize)
	put32(sb.NumBlocks)
	put32(sb.FNTStart)
	put32(sb.FNTEntrySize)
	put32(sb.FNTEntries)
	put32(sb.DABPTStart)
	put32(sb.DABPTEntrySize)
	put32(sb.DABPTEntries)
	put32(sb.BPTStart)
	put32(sb.BPTEntriesPerBlock)
	put32(sb.BPTEntries)
	put32(sb.DataStart)
	put32(sb.FreeBitmapStart)
	put32(sb.FreeBitmapBlocks)
	put32(sb.BPTBitmapStart)
	put32(sb.BPTBitmapBlocks)
	// remainder is zero padding
	return buf
}

func (sb *superblock) unpack(b []byte) error {
	if len(b) < BlockSize { return io.ErrUnexpectedEOF }
	copy(sb.Magic[:], b[0:8])
	o := 8
	get32 := func() uint32 { v := binary.LittleEndian.Uint32(b[o:o+4]); o += 4; return v }
	sb.Version = get32()
	sb.BlockSize = get32()
	sb.NumBlocks = get32()
	sb.FNTStart = get32()
	sb.FNTEntrySize = get32()
	sb.FNTEntries = get32()
	sb.DABPTStart = get32()
	sb.DABPTEntrySize = get32()
	sb.DABPTEntries = get32()
	sb.BPTStart = get32()
	sb.BPTEntriesPerBlock = get32()
	sb.BPTEntries = get32()
	sb.DataStart = get32()
	sb.FreeBitmapStart = get32()
	sb.FreeBitmapBlocks = get32()
	sb.BPTBitmapStart = get32()
	sb.BPTBitmapBlocks = get32()
	return nil
}

func readSuperblock(d *Disk) (*superblock, error) {
	if d == nil || len(d.Data) < BlockSize { return nil, errors.New("disk not initialized") }
	var sb superblock
	if err := sb.unpack(d.Data[0:BlockSize]); err != nil { return nil, err }
	if string(bytes.TrimRight(sb.Magic[:], "\x00")) != MagicString {
		return nil, errors.New("filesystem not formatted or bad magic")
	}
	if sb.BlockSize != BlockSize { return nil, fmt.Errorf("unsupported block size %d", sb.BlockSize) }
	return &sb, nil
}

func writeSuperblock(d *Disk, sb *superblock) {
	copy(d.Data[0:BlockSize], sb.pack())
}

// FNT entry: 56-byte name, 4-byte DABPT index, 4-byte flags

type fntEntry struct {
	Name   [56]byte
	Inode  uint32 // index into DABPT table
	Flags  uint32 // bit0: used
}

func (e *fntEntry) setName(s string) {
	if len(s) > 56 { s = s[:56] }
	copy(e.Name[:], []byte(s))
	if len(s) < 56 { e.Name[len(s)] = 0 }
}

func (e *fntEntry) getName() string {
	return string(bytes.TrimRight(e.Name[:], "\x00"))
}

func (e *fntEntry) used() bool { return (e.Flags & 1) == 1 }

func (e *fntEntry) clear() { *e = fntEntry{} }

// DABPT entry: 64 bytes

type dabptEntry struct {
	FileSize     uint64
	MTimeUnix    uint64
	FirstBPT     uint32 // index in BPT table
	LinkCount    uint32
	UserName     [40]byte
}

func (e *dabptEntry) setUser(s string) { if len(s) > 40 { s = s[:40] }; copy(e.UserName[:], []byte(s)) }
func (e *dabptEntry) getUser() string { return string(bytes.TrimRight(e.UserName[:], "\x00")) }

// BPT entry: eight 32-bit values; [0..6] are absolute data block numbers; [7] is next BPT entry index (or InvalidIndex)

type bptEntry struct { Pointers [BPTPointersPerEntry]uint32 }

// ---------------- Utilities ----------------

func ceilDiv(a, b uint32) uint32 { return (a + b - 1) / b }

func bitmapSet(b []byte, idx uint32, val bool) {
	byteIdx := idx / 8
	bit := idx % 8
	if int(byteIdx) >= len(b) { return }
	if val { b[byteIdx] |= (1 << bit) } else { b[byteIdx] &^= (1 << bit) }
}

func bitmapGet(b []byte, idx uint32) bool {
	byteIdx := idx / 8
	bit := idx % 8
	if int(byteIdx) >= len(b) { return false }
	return (b[byteIdx] & (1 << bit)) != 0
}

// ---------------- Formatting and layout ----------------

func FormatFS(d *Disk, fntEntries uint32, dabptEntries uint32) error {
	if d == nil { return errors.New("disk is nil") }
	nb := d.NumBlocks()
	if nb < 8 { return fmt.Errorf("disk too small: %d blocks", nb) }

	freeBitmapBlocks := ceilDiv(nb, 2048)
	fntEntrySize := uint32(64)
	dabptEntrySize := uint32(64)
	fntBlocks := ceilDiv(fntEntries*fntEntrySize, BlockSize)
	dabptBlocks := ceilDiv(dabptEntries*dabptEntrySize, BlockSize)

	// Iteratively solve for data/bpt sizes
	xData := nb // initial guess
	var bptEntries, bptBlocks, bptBitmapBlocks uint32
	for iter := 0; iter < 16; iter++ {
		// available after accounting fixed regions
        fixed := uint32(1) + freeBitmapBlocks + fntBlocks + dabptBlocks
        if fixed >= nb { return errors.New("metadata exceeds disk size") }
		// guess BPT entries for current data blocks
		bptEntries = ceilDiv(xData, BPTDataPointersPerEntry)
		bptBlocks = ceilDiv(bptEntries, uint32(8)) // 8 entries per 256B block
		bptBitmapBlocks = ceilDiv(bptEntries, 2048)
		if fixed + bptBlocks + bptBitmapBlocks >= nb { return errors.New("BPT exceeds disk size") }
		newData := nb - fixed - bptBlocks - bptBitmapBlocks
		if newData == xData { break }
		xData = newData
	}
	if xData == 0 { return errors.New("no space for data blocks") }

	// Assign regions
	sb := superblock{ Version: 1, BlockSize: BlockSize, NumBlocks: nb }
	copy(sb.Magic[:], []byte(MagicString))
	// Order: [0] superblock
	sb.FreeBitmapStart = 1
	sb.FreeBitmapBlocks = freeBitmapBlocks
	sb.FNTStart = sb.FreeBitmapStart + sb.FreeBitmapBlocks
	sb.FNTEntrySize = fntEntrySize
	sb.FNTEntries = fntEntries
	fntBlocks = ceilDiv(fntEntries*fntEntrySize, BlockSize)
	sb.DABPTStart = sb.FNTStart + fntBlocks
	sb.DABPTEntrySize = dabptEntrySize
	sb.DABPTEntries = dabptEntries
	// BPT bitmap then BPT table
	sb.BPTBitmapStart = sb.DABPTStart + dabptBlocks
	sb.BPTBitmapBlocks = bptBitmapBlocks
	sb.BPTStart = sb.BPTBitmapStart + sb.BPTBitmapBlocks
	sb.BPTEntriesPerBlock = 8
	sb.BPTEntries = bptEntries
	sb.DataStart = sb.BPTStart + bptBlocks

	if sb.DataStart + xData > nb { return errors.New("layout computation overflow") }

	// Initialize disk
	for i := range d.Data { d.Data[i] = 0 }
	writeSuperblock(d, &sb)

	// Initialize free bitmap: mark metadata and BPT blocks used, data free
	freeBM := regionBytes(d, sb.FreeBitmapStart, sb.FreeBitmapBlocks)
	markUsed := func(blockIdx uint32) { bitmapSet(freeBM, blockIdx, true) }
	// superblock
	markUsed(0)
	// free bitmap blocks
	for b := sb.FreeBitmapStart; b < sb.FreeBitmapStart+sb.FreeBitmapBlocks; b++ { markUsed(b) }
	// FNT
	for b := sb.FNTStart; b < sb.DABPTStart; b++ { markUsed(b) }
	// DABPT
	for b := sb.DABPTStart; b < sb.BPTBitmapStart; b++ { markUsed(b) }
	// BPT bitmap
	for b := sb.BPTBitmapStart; b < sb.BPTStart; b++ { markUsed(b) }
	// BPT table
	for b := sb.BPTStart; b < sb.DataStart; b++ { markUsed(b) }
	// data blocks left as 0 (free)

	// Initialize BPT bitmap: all entries free (0)
	bptBM := regionBytes(d, sb.BPTBitmapStart, sb.BPTBitmapBlocks)
	for i := range bptBM { bptBM[i] = 0 }

	// Initialize DABPT entries
	for i := uint32(0); i < dabptEntries; i++ {
		de := dabptEntry{ FirstBPT: InvalidIndex }
		writeDABPTEntry(d, &sb, i, &de)
	}
	// Initialize FNT entries (clear)
	for i := uint32(0); i < fntEntries; i++ {
		var fe fntEntry
		writeFNTEntry(d, &sb, i, &fe)
	}
	// Initialize BPT entries to InvalidIndex pointers
	for i := uint32(0); i < bptEntries; i++ {
		var be bptEntry
		for j := 0; j < BPTPointersPerEntry; j++ { be.Pointers[j] = InvalidIndex }
		writeBPTEntry(d, &sb, i, &be)
	}

	return nil
}

func regionBytes(d *Disk, startBlock uint32, numBlocks uint32) []byte {
	start := int(startBlock) * BlockSize
	end := int(startBlock+numBlocks) * BlockSize
	return d.Data[start:end]
}

// ---------------- Table accessors ----------------

func readFNTEntry(d *Disk, sb *superblock, idx uint32) (fntEntry, error) {
	if idx >= sb.FNTEntries { return fntEntry{}, io.ErrUnexpectedEOF }
	offset := int(sb.FNTStart)*BlockSize + int(idx)*int(sb.FNTEntrySize)
	b := d.Data[offset : offset+int(sb.FNTEntrySize)]
	var e fntEntry
	copy(e.Name[:], b[0:56])
	e.Inode = binary.LittleEndian.Uint32(b[56:60])
	e.Flags = binary.LittleEndian.Uint32(b[60:64])
	return e, nil
}

func writeFNTEntry(d *Disk, sb *superblock, idx uint32, e *fntEntry) {
	offset := int(sb.FNTStart)*BlockSize + int(idx)*int(sb.FNTEntrySize)
	b := d.Data[offset : offset+int(sb.FNTEntrySize)]
	copy(b[0:56], e.Name[:])
	binary.LittleEndian.PutUint32(b[56:60], e.Inode)
	binary.LittleEndian.PutUint32(b[60:64], e.Flags)
}

func readDABPTEntry(d *Disk, sb *superblock, idx uint32) (dabptEntry, error) {
	if idx >= sb.DABPTEntries { return dabptEntry{}, io.ErrUnexpectedEOF }
	offset := int(sb.DABPTStart)*BlockSize + int(idx)*int(sb.DABPTEntrySize)
	b := d.Data[offset : offset+int(sb.DABPTEntrySize)]
	var e dabptEntry
	e.FileSize = binary.LittleEndian.Uint64(b[0:8])
	e.MTimeUnix = binary.LittleEndian.Uint64(b[8:16])
	e.FirstBPT = binary.LittleEndian.Uint32(b[16:20])
	e.LinkCount = binary.LittleEndian.Uint32(b[20:24])
	copy(e.UserName[:], b[24:64])
	return e, nil
}

func writeDABPTEntry(d *Disk, sb *superblock, idx uint32, e *dabptEntry) {
	offset := int(sb.DABPTStart)*BlockSize + int(idx)*int(sb.DABPTEntrySize)
	b := d.Data[offset : offset+int(sb.DABPTEntrySize)]
	binary.LittleEndian.PutUint64(b[0:8], e.FileSize)
	binary.LittleEndian.PutUint64(b[8:16], e.MTimeUnix)
	binary.LittleEndian.PutUint32(b[16:20], e.FirstBPT)
	binary.LittleEndian.PutUint32(b[20:24], e.LinkCount)
	copy(b[24:64], e.UserName[:])
}

func readBPTEntry(d *Disk, sb *superblock, idx uint32) (bptEntry, error) {
	if idx >= sb.BPTEntries { return bptEntry{}, io.ErrUnexpectedEOF }
	block := sb.BPTStart + (idx / 8)
	entryInBlock := idx % 8
	offset := int(block)*BlockSize + int(entryInBlock)*32
	b := d.Data[offset : offset+32]
	var e bptEntry
	for i := 0; i < BPTPointersPerEntry; i++ {
		e.Pointers[i] = binary.LittleEndian.Uint32(b[i*4 : (i+1)*4])
	}
	return e, nil
}

func writeBPTEntry(d *Disk, sb *superblock, idx uint32, e *bptEntry) {
	block := sb.BPTStart + (idx / 8)
	entryInBlock := idx % 8
	offset := int(block)*BlockSize + int(entryInBlock)*32
	b := d.Data[offset : offset+32]
	for i := 0; i < BPTPointersPerEntry; i++ {
		binary.LittleEndian.PutUint32(b[i*4:(i+1)*4], e.Pointers[i])
	}
}

// ---------------- Core ops ----------------

func List(d *Disk) (string, error) {
	sb, err := readSuperblock(d)
	if err != nil { return "", err }
	var b strings.Builder
	fmt.Fprintf(&b, "FS: blocks=%d, blockSize=%d\n", sb.NumBlocks, sb.BlockSize)
	used, free := countUsedFreeBlocks(d, sb)
	fmt.Fprintf(&b, "Used blocks: %d, Free blocks: %d\n", used, free)
	fmt.Fprintf(&b, "Files:\n")
	for i := uint32(0); i < sb.FNTEntries; i++ {
		fe, _ := readFNTEntry(d, sb, i)
		if !fe.used() { continue }
		de, _ := readDABPTEntry(d, sb, fe.Inode)
		fmt.Fprintf(&b, "- %s  size=%d  user=%s  mtime=%s  links=%d\n",
			fe.getName(), de.FileSize, de.getUser(), time.Unix(int64(de.MTimeUnix), 0).Format(time.RFC3339), de.LinkCount)
	}
	return b.String(), nil
}

func countUsedFreeBlocks(d *Disk, sb *superblock) (uint32, uint32) {
	bm := regionBytes(d, sb.FreeBitmapStart, sb.FreeBitmapBlocks)
	var used uint32
	for i := uint32(0); i < sb.NumBlocks; i++ { if bitmapGet(bm, i) { used++ } }
	return used, sb.NumBlocks - used
}

func Put(d *Disk, name string, data []byte, user string) error {
	if len(name) == 0 { return errors.New("empty name") }
	sb, err := readSuperblock(d)
	if err != nil { return err }
	if _, _, ok := findFNTByName(d, sb, name); ok { return fmt.Errorf("file exists: %s", name) }
	inodeIdx, err := allocDABPTEntry(d, sb)
	if err != nil { return err }
	bptIdx, dataBlocksUsed, err := writeDataToBlocks(d, sb, data)
	if err != nil { return err }
	// write DABPT
	de := dabptEntry{ FileSize: uint64(len(data)), MTimeUnix: uint64(time.Now().Unix()), FirstBPT: bptIdx, LinkCount: 1 }
	de.setUser(user)
	writeDABPTEntry(d, sb, inodeIdx, &de)
	// write FNT entry
	feIdx, err := allocFNTEntry(d, sb)
	if err != nil { return err }
	fe := fntEntry{ Inode: inodeIdx, Flags: 1 }
	fe.setName(name)
	writeFNTEntry(d, sb, feIdx, &fe)
	_ = dataBlocksUsed
	return nil
}

func Get(d *Disk, name string) ([]byte, error) {
	sb, err := readSuperblock(d)
	if err != nil { return nil, err }
	_, fe, ok := findFNTByName(d, sb, name)
	if !ok { return nil, os.ErrNotExist }
	de, _ := readDABPTEntry(d, sb, fe.Inode)
	return readDataFromBlocks(d, sb, de.FirstBPT, de.FileSize)
}

func Rename(d *Disk, oldName, newName string) error {
	sb, err := readSuperblock(d)
	if err != nil { return err }
	idx, fe, ok := findFNTByName(d, sb, oldName)
	if !ok { return os.ErrNotExist }
	if _, _, ok := findFNTByName(d, sb, newName); ok { return fmt.Errorf("target exists: %s", newName) }
	fe.setName(newName)
	writeFNTEntry(d, sb, idx, &fe)
	return nil
}

func Link(d *Disk, existing, newName string) error {
	sb, err := readSuperblock(d)
	if err != nil { return err }
	_, fe, ok := findFNTByName(d, sb, existing)
	if !ok { return os.ErrNotExist }
	if _, _, ok := findFNTByName(d, sb, newName); ok { return fmt.Errorf("target exists: %s", newName) }
	// allocate new FNT entry pointing to same inode
	idx, err := allocFNTEntry(d, sb)
	if err != nil { return err }
	newFe := fntEntry{ Inode: fe.Inode, Flags: 1 }
	newFe.setName(newName)
	writeFNTEntry(d, sb, idx, &newFe)
	// increment link count
	de, _ := readDABPTEntry(d, sb, fe.Inode)
	if de.LinkCount == 0 { de.LinkCount = 1 } // safety
	de.LinkCount++
	writeDABPTEntry(d, sb, fe.Inode, &de)
	return nil
}

func Unlink(d *Disk, name string) error {
	sb, err := readSuperblock(d)
	if err != nil { return err }
	idx, fe, ok := findFNTByName(d, sb, name)
	if !ok { return os.ErrNotExist }
	// clear FNT entry
	var zero fntEntry
	writeFNTEntry(d, sb, idx, &zero)
	// decrement link count and possibly free data
	de, _ := readDABPTEntry(d, sb, fe.Inode)
	if de.LinkCount > 1 {
		de.LinkCount--
		writeDABPTEntry(d, sb, fe.Inode, &de)
		return nil
	}
	// last link: free blocks and BPT entries and DABPT entry
	if de.FirstBPT != InvalidIndex {
		freeDataChain(d, sb, de.FirstBPT)
	}
	// reset DABPT entry
	writeDABPTEntry(d, sb, fe.Inode, &dabptEntry{ FirstBPT: InvalidIndex })
	return nil
}

// ---------------- Allocation helpers ----------------

func allocFNTEntry(d *Disk, sb *superblock) (uint32, error) {
	for i := uint32(0); i < sb.FNTEntries; i++ {
		e, _ := readFNTEntry(d, sb, i)
		if !e.used() && e.getName() == "" { return i, nil }
	}
	return 0, errors.New("no free FNT entries")
}

func findFNTByName(d *Disk, sb *superblock, name string) (uint32, fntEntry, bool) {
	for i := uint32(0); i < sb.FNTEntries; i++ {
		e, _ := readFNTEntry(d, sb, i)
		if e.used() && e.getName() == name { return i, e, true }
	}
	return 0, fntEntry{}, false
}

func allocDABPTEntry(d *Disk, sb *superblock) (uint32, error) {
	for i := uint32(0); i < sb.DABPTEntries; i++ {
		e, _ := readDABPTEntry(d, sb, i)
		if e.LinkCount == 0 && e.FirstBPT == InvalidIndex { return i, nil }
	}
	return 0, errors.New("no free DABPT entries")
}

func allocBPTEntry(d *Disk, sb *superblock) (uint32, error) {
	bm := regionBytes(d, sb.BPTBitmapStart, sb.BPTBitmapBlocks)
	for i := uint32(0); i < sb.BPTEntries; i++ {
		if !bitmapGet(bm, i) {
			bitmapSet(bm, i, true)
			return i, nil
		}
	}
	return 0, errors.New("no free BPT entries")
}

func freeBPTEntry(d *Disk, sb *superblock, idx uint32) {
	bm := regionBytes(d, sb.BPTBitmapStart, sb.BPTBitmapBlocks)
	bitmapSet(bm, idx, false)
}

func allocDataBlock(d *Disk, sb *superblock) (uint32, error) {
	bm := regionBytes(d, sb.FreeBitmapStart, sb.FreeBitmapBlocks)
	for i := sb.DataStart; i < sb.NumBlocks; i++ {
		if !bitmapGet(bm, i) {
			bitmapSet(bm, i, true)
			return i, nil
		}
	}
	return 0, errors.New("no free data blocks")
}

func freeDataBlock(d *Disk, sb *superblock, idx uint32) {
	bm := regionBytes(d, sb.FreeBitmapStart, sb.FreeBitmapBlocks)
	bitmapSet(bm, idx, false)
}

// ---------------- Data IO via BPT chain ----------------

func writeDataToBlocks(d *Disk, sb *superblock, data []byte) (firstBPT uint32, blocksUsed uint32, err error) {
	if len(data) == 0 {
		return InvalidIndex, 0, nil
	}
	var headIdx uint32 = InvalidIndex
	var tailIdx uint32 = InvalidIndex
	remaining := data
	for len(remaining) > 0 {
		// allocate a BPT entry
		bptIdx, err := allocBPTEntry(d, sb)
		if err != nil { return InvalidIndex, 0, err }
		be := bptEntry{}
		for i := 0; i < BPTPointersPerEntry; i++ { be.Pointers[i] = InvalidIndex }
		// fill up to 7 data blocks
		for i := 0; i < BPTDataPointersPerEntry && len(remaining) > 0; i++ {
			db, err := allocDataBlock(d, sb)
			if err != nil { return InvalidIndex, blocksUsed, err }
			be.Pointers[i] = db
			blocksUsed++
			// write data into block
			blk := regionBytes(d, db, 1)
			n := copy(blk, remaining)
			if n < len(blk) { for j := n; j < len(blk); j++ { blk[j] = 0 } }
			remaining = remaining[n:]
		}
		// no next yet
		be.Pointers[BPTPointersPerEntry-1] = InvalidIndex
		writeBPTEntry(d, sb, bptIdx, &be)
		if headIdx == InvalidIndex { headIdx = bptIdx }
		if tailIdx != InvalidIndex {
			tail, _ := readBPTEntry(d, sb, tailIdx)
			tail.Pointers[BPTPointersPerEntry-1] = bptIdx
			writeBPTEntry(d, sb, tailIdx, &tail)
		}
		tailIdx = bptIdx
	}
	return headIdx, blocksUsed, nil
}

func readDataFromBlocks(d *Disk, sb *superblock, firstBPT uint32, size uint64) ([]byte, error) {
	if firstBPT == InvalidIndex || size == 0 { return []byte{}, nil }
	buf := make([]byte, 0, size)
	cur := firstBPT
	var toRead = size
	for cur != InvalidIndex && toRead > 0 {
		be, err := readBPTEntry(d, sb, cur)
		if err != nil { return nil, err }
		for i := 0; i < BPTDataPointersPerEntry && toRead > 0; i++ {
			blkIdx := be.Pointers[i]
			if blkIdx == InvalidIndex { break }
			blk := regionBytes(d, blkIdx, 1)
			need := int(toRead)
			if need > BlockSize { need = BlockSize }
			buf = append(buf, blk[:need]...)
			toRead -= uint64(need)
		}
		cur = be.Pointers[BPTPointersPerEntry-1]
	}
	return buf, nil
}

func freeDataChain(d *Disk, sb *superblock, firstBPT uint32) {
	cur := firstBPT
	for cur != InvalidIndex {
		be, _ := readBPTEntry(d, sb, cur)
		// free data blocks
		for i := 0; i < BPTDataPointersPerEntry; i++ {
			if be.Pointers[i] != InvalidIndex { freeDataBlock(d, sb, be.Pointers[i]) }
		}
		next := be.Pointers[BPTPointersPerEntry-1]
		// clear entry
		for i := 0; i < BPTPointersPerEntry; i++ { be.Pointers[i] = InvalidIndex }
		writeBPTEntry(d, sb, cur, &be)
		freeBPTEntry(d, sb, cur)
		cur = next
	}
}
