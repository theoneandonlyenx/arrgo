package backup

// SetRenameFile replaces the rename that swaps a restore into place and
// returns a function that restores it.
func SetRenameFile(f func(oldpath, newpath string) error) func() {
	prev := renameFile
	renameFile = f
	return func() { renameFile = prev }
}
