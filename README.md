# FS - Educational File System (CSE 3320)

This is a small file system implemented in Go for CSE 3320 (Operating Systems).
It stores data in a single file (disk image) composed of fixed 256-byte blocks.

It implements a flat directory with a File Name Table (FNT), a Directory and Attribute/Block Pointer Table (DABPT), and a Block Pointer Table (BPT) with CP/M-like extents (7 direct block pointers + 1 chain pointer).

## Build

```bash
go build ./cmd/fs
```

## Usage

You can chain multiple commands in one invocation to keep in-memory state:

```bash
./fs createfs 4096 formatfs 256 512 savefs disk01
./fs openfs disk01 put /etc/hostname list savefs disk01
./fs openfs disk01 get hostname ./host_copy
```

Commands:
- createfs <#blocks>
- formatfs <#filenames> <#DABPTentries>
- savefs <file>
- openfs <file>
- list
- put <host_path>
- get <fs_name> [host_out]
- rename <old> <new>
- remove <name>
- link <existing> <newname>
- unlink <name>
- user <name>

Notes:
- Block size is fixed at 256 bytes.
- FNT and DABPT entry sizes are 64 bytes each.
- BPT entries contain 7 data block pointers; the 8th chains to another BPT entry.
- Free space is tracked via a bitmap over the entire disk; metadata regions are pre-marked used.
- User command sets the owner for subsequently stored files.
