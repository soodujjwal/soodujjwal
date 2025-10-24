package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fs/internal/fsys"
)

type appState struct {
	disk       *fsys.Disk
	currentUser string
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printHelp()
		return
	}

	state := &appState{currentUser: "root"}

	// Allow multiple commands in a single invocation: fs <cmd> [args] <cmd> [args] ...
	for i := 0; i < len(args); {
		cmd := strings.ToLower(args[i])
		i++
		switch cmd {
		case "createfs":
			if i >= len(args) { fatalf("createfs requires #ofblocks") }
			n, err := parseUint32(args[i])
			i++
			check(err)
			if n == 0 { fatalf("#ofblocks must be > 0") }
			state.disk = fsys.NewDisk(n)
			fmt.Printf("Created in-memory FS with %d blocks (256 bytes each)\n", n)

		case "formatfs":
			if state.disk == nil { fatalf("no disk in memory; run createfs or openfs first") }
			if i+1 >= len(args) { fatalf("formatfs requires #filenames and #DABPTentries") }
			fntCount, err := parseUint32(args[i])
			i++
			check(err)
			dabptCount, err := parseUint32(args[i])
			i++
			check(err)
			check(fsys.FormatFS(state.disk, fntCount, dabptCount))
			fmt.Printf("Formatted FS: FNT=%d entries, DABPT=%d entries\n", fntCount, dabptCount)

		case "savefs":
			if state.disk == nil { fatalf("no disk to save; create or open first") }
			if i >= len(args) { fatalf("savefs requires output file name") }
			name := args[i]
			i++
			check(state.disk.SaveToFile(name))
			fmt.Printf("Saved disk image to %s (%d bytes)\n", name, len(state.disk.Data))

		case "openfs":
			if i >= len(args) { fatalf("openfs requires file name") }
			name := args[i]
			i++
			d, err := fsys.LoadFromFile(name)
			check(err)
			state.disk = d
			fmt.Printf("Opened disk image %s (%d blocks)\n", name, d.NumBlocks())

		case "list":
			mustHaveDisk(state)
			out, err := fsys.List(state.disk)
			check(err)
			fmt.Println(out)

		case "put":
			mustHaveDisk(state)
			if i >= len(args) { fatalf("put requires a host OS file path") }
			path := args[i]
			i++
			base := filepath.Base(path)
			content, err := os.ReadFile(path)
			check(err)
			check(fsys.Put(state.disk, base, content, state.currentUser))
			fmt.Printf("Stored file '%s' (%d bytes) as '%s'\n", path, len(content), base)

		case "get":
			mustHaveDisk(state)
			if i >= len(args) { fatalf("get requires a FS file name") }
			name := args[i]
			i++
			var outPath string
			if i < len(args) && !isCommand(args[i]) {
				outPath = args[i]
				i++
			} else {
				outPath = name
			}
			data, err := fsys.Get(state.disk, name)
			check(err)
			check(os.WriteFile(outPath, data, 0644))
			fmt.Printf("Extracted '%s' to '%s' (%d bytes)\n", name, outPath, len(data))

		case "rename":
			mustHaveDisk(state)
			if i+1 >= len(args) { fatalf("rename requires oldname and newname") }
			oldName := args[i]
			i++
			newName := args[i]
			i++
			check(fsys.Rename(state.disk, oldName, newName))
			fmt.Printf("Renamed '%s' to '%s'\n", oldName, newName)

		case "remove":
			mustHaveDisk(state)
			if i >= len(args) { fatalf("remove requires file name") }
			name := args[i]
			i++
			check(fsys.Unlink(state.disk, name))
			fmt.Printf("Removed '%s'\n", name)

		case "link":
			mustHaveDisk(state)
			if i+1 >= len(args) { fatalf("link requires existingName newName") }
			src := args[i]
			i++
			dst := args[i]
			i++
			check(fsys.Link(state.disk, src, dst))
			fmt.Printf("Linked '%s' -> '%s'\n", dst, src)

		case "unlink":
			mustHaveDisk(state)
			if i >= len(args) { fatalf("unlink requires file name") }
			name := args[i]
			i++
			check(fsys.Unlink(state.disk, name))
			fmt.Printf("Unlinked '%s'\n", name)

		case "user":
			if i >= len(args) { fatalf("user requires a name") }
			state.currentUser = truncateTo(args[i], 40)
			i++
			fmt.Printf("Current user set to '%s'\n", state.currentUser)

		default:
			fatalf("unknown command: %s", cmd)
		}
	}
}

func mustHaveDisk(state *appState) {
	if state.disk == nil {
		fatalf("no disk in memory; run createfs or openfs first")
	}
}

func isCommand(s string) bool {
	s = strings.ToLower(s)
	switch s {
	case "createfs", "formatfs", "savefs", "openfs", "list", "remove", "rename", "put", "get", "user", "link", "unlink", "help":
		return true
	default:
		return false
	}
}

func parseUint32(s string) (uint32, error) {
	v, err := strconv.ParseUint(s, 10, 32)
	return uint32(v), err
}

func check(err error) {
	if err != nil { fatalf("%v", err) }
}

func fatalf(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}

func printHelp() {
	fmt.Println(`FS - simple educational filesystem
Usage: fs <cmd> [args] ...
Commands (can be chained in one invocation):
  createfs <#blocks>
  formatfs <#filenames> <#DABPTentries>
  savefs <file>
  openfs <file>
  list
  put <host_path>
  get <fs_name> [host_out]
  rename <old> <new>
  remove <name>
  link <existing> <newname>
  unlink <name>
  user <name>
`)
}

func truncateTo(s string, n int) string {
	if len(s) <= n { return s }
	return s[:n]
}

// Guard unused imports in case some platforms differ
var _ = errors.New
