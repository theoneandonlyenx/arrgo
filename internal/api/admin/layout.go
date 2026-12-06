package admin

// layoutSources groups the library-layout services: naming, root folders,
// renaming/moving files and backups. Each is optional; its routes answer 503
// until it is set.
type layoutSources struct {
	naming  NamingSource
	roots   RootFolderSource
	rename  RenameSource
	backups BackupSource
}
