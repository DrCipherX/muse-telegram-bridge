package poll

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Media notes: the short "[... فرستاده شد — فایل: ...]" texts the
// worker sees in place of a downloaded photo, voice note, video
// or album. The wording is user-facing, so it is byte-identical
// to the Python bridge's notes.

// MediaNote is the success note, with an optional caption.
func MediaNote(kind, dest, caption string) string {
	note := fmt.Sprintf("[%s فرستاده شد — فایل: %s]", kind, dest)
	if caption != "" {
		note += " کپشن: " + caption
	}
	return note
}

// MediaFailedNote is the download-failure note.
func MediaFailedNote(kind string) string {
	return fmt.Sprintf("[%s فرستاده شد ولی دانلودش ناموفق بود]", kind)
}

// AlbumNote is the album note for a flushed media group.
func AlbumNote(paths []string, caption string) string {
	note := fmt.Sprintf("[آلبوم — %d فایل فرستاده شد: %s]", len(paths), strings.Join(paths, "، "))
	if caption != "" {
		note += " کپشن: " + caption
	}
	return note
}

// MediaDest is the destination filename: files/<update_id>-<kind><ext>.
func MediaDest(base string, updID int64, kind, ext string) string {
	return filepath.Join(base, "files", fmt.Sprintf("%d-%s%s", updID, kind, ext))
}
