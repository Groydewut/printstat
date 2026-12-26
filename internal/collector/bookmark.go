package collector

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
)

// bookmarkXML формирует XML-закладку для EvtCreateBookmark/EvtSubscribe.
func bookmarkXML(channel string, recordID int64) string {
	var b []byte
	b = append(b, `<BookmarkList><Bookmark Channel="`...)
	var esc []byte
	{
		var buf = &xmlEscape{buf: &esc}
		_ = xml.EscapeText(buf, []byte(channel))
	}
	b = append(b, esc...)
	b = append(b, fmt.Sprintf(`" RecordId="%d" IsCurrent="True"/></BookmarkList>`, recordID)...)
	return string(b)
}

// xmlEscape — адаптер, чтобы не тянуть bytes.Buffer в горячий путь.
type xmlEscape struct{ buf *[]byte }

func (w *xmlEscape) Write(p []byte) (int, error) {
	*w.buf = append(*w.buf, p...)
	return len(p), nil
}

type bookmarkFileXML struct {
	Bookmarks []struct {
		Channel  string `xml:"Channel,attr"`
		RecordID int64  `xml:"RecordId,attr"`
	} `xml:"Bookmark"`
}

// loadBookmark читает RecordId сохранённой закладки для указанного канала.
func loadBookmark(path, channel string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var doc bookmarkFileXML
	if err := xml.Unmarshal(data, &doc); err != nil {
		return 0, fmt.Errorf("parse bookmark: %w", err)
	}
	for _, b := range doc.Bookmarks {
		if b.Channel == channel && b.RecordID > 0 {
			return b.RecordID, nil
		}
	}
	return 0, fmt.Errorf("bookmark for channel %q not found", channel)
}

// saveBookmark атомарно сохраняет закладку (временный файл + rename).
func saveBookmark(path, channel string, recordID int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(bookmarkXML(channel, recordID)), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
