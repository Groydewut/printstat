package service

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// spillFile — FIFO-файл перелива (JSONL, одна запись pendingRecord на строку).
//
// Семантика:
//   - Append дописывает записи в конец; при превышении maxBytes файл
//     компактится: сначала бесплатно отбрасывается уже прочитанный префикс
//     (offset), затем — самые старые оставшиеся строки до low-water уровня;
//   - PeekBatch читает до limit валидных записей начиная с offset и сообщает
//     consumed — сколько байт префикса можно считать обработанными;
//   - Commit сдвигает offset; при полном вычитывании файл удаляется,
//     при вычитывании не менее половины — компактится.
//
// Префикс, обработанный в БД, но ещё не компактированный, при рестарте может
// быть прочитан повторно — записи идемпотентны (job_uid/event_uid/upsert).
type spillFile struct {
	path     string
	maxBytes int64

	mu     sync.Mutex
	offset int64 // прочитанный (обработанный) префикс файла, байт
	size   int64 // текущий размер файла, байт (0 — файла нет)
}

func newSpillFile(path string, maxBytes int64) *spillFile {
	return &spillFile{path: path, maxBytes: maxBytes}
}

// syncLocked обновляет size по фактическому размеру файла.
func (f *spillFile) syncLocked() {
	st, err := os.Stat(f.path)
	if err != nil {
		f.size = 0
		f.offset = 0
		return
	}
	f.size = st.Size()
	if f.offset > f.size {
		f.offset = 0
	}
}

// Pending сообщает, сколько байт файла ещё не обработано.
func (f *spillFile) Pending() int64 {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncLocked()
	if f.size <= f.offset {
		return 0
	}
	return f.size - f.offset
}

func encodeRecord(rec pendingRecord) ([]byte, error) {
	line, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("spill: encode record: %w", err)
	}
	return append(line, '\n'), nil
}

// Append добавляет записи в хвост файла, соблюдая maxBytes.
// Возвращает количество отброшенных самых старых записей.
func (f *spillFile) Append(recs ...pendingRecord) (dropped int, err error) {
	if f == nil || len(recs) == 0 {
		return 0, nil
	}
	var data []byte
	for _, rec := range recs {
		line, err := encodeRecord(rec)
		if err != nil {
			return 0, err
		}
		data = append(data, line...)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncLocked()

	if f.size > 0 {
		// Если прошлая запись оборвалась (нет завершающего '\n'), отделяем её
		// от новой, чтобы не склеить повреждённый хвост с валидной записью.
		if b, ok := lastByte(f.path); ok && b != '\n' {
			data = append([]byte{'\n'}, data...)
		}
	}
	if f.size-f.offset+int64(len(data)) <= f.maxBytes {
		if err := f.appendRawLocked(data); err != nil {
			return 0, err
		}
		f.size += int64(len(data))
		return 0, nil
	}
	return f.appendWithTrimLocked(data)
}

// lastByte читает последний байт файла (ok=false, если файл пуст/недоступен).
func lastByte(path string) (byte, bool) {
	file, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || st.Size() == 0 {
		return 0, false
	}
	var buf [1]byte
	if _, err := file.ReadAt(buf[:], st.Size()-1); err != nil {
		return 0, false
	}
	return buf[0], true
}

func (f *spillFile) appendRawLocked(data []byte) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return fmt.Errorf("spill: mkdir: %w", err)
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("spill: open: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("spill: append: %w", err)
	}
	return file.Close()
}

// appendWithTrimLocked читает необработанный хвост файла, отбрасывает самые
// старые строки (если нужно — с запасом до 3/4 maxBytes) и атомарно
// перезаписывает файл вместе с новыми данными.
func (f *spillFile) appendWithTrimLocked(data []byte) (dropped int, err error) {
	if int64(len(data)) > f.maxBytes {
		// Одна запись больше лимита файла: не пишем её вовсе.
		return 1, nil
	}
	var existing []byte
	if f.size > f.offset {
		file, openErr := os.Open(f.path)
		if openErr != nil && !errors.Is(openErr, os.ErrNotExist) {
			return 0, fmt.Errorf("spill: open for trim: %w", openErr)
		}
		if openErr == nil {
			if _, err := file.Seek(f.offset, io.SeekStart); err != nil {
				_ = file.Close()
				return 0, fmt.Errorf("spill: seek for trim: %w", err)
			}
			existing, err = io.ReadAll(io.LimitReader(file, f.size-f.offset))
			_ = file.Close()
			if err != nil {
				return 0, fmt.Errorf("spill: read for trim: %w", err)
			}
		}
	}

	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		// Оборванная последняя строка после сбоя: отделяем её от новой записи.
		existing = append(existing, '\n')
	}
	lines := splitLines(existing)
	total := int64(len(data))
	for _, ln := range lines {
		total += int64(len(ln))
	}
	// При переполнении освобождаем место с запасом до low-water (3/4 лимита),
	// чтобы не переписывать файл на каждой следующей записи.
	lowWater := f.maxBytes * 3 / 4
	if lowWater < 1 {
		lowWater = max(f.maxBytes, 1)
	}
	dropCount := 0
	for dropCount < len(lines) && total > lowWater {
		total -= int64(len(lines[dropCount]))
		dropCount++
	}
	kept := lines[dropCount:]

	buf := make([]byte, 0, total)
	for _, ln := range kept {
		buf = append(buf, ln...)
	}
	buf = append(buf, data...)
	if err := writeFileAtomic(f.path, buf); err != nil {
		return dropCount, err
	}
	f.offset = 0
	f.size = int64(len(buf))
	return dropCount, nil
}

// splitLines режет байты на строки, сохраняя '\n' в конце каждой.
func splitLines(data []byte) [][]byte {
	var lines [][]byte
	for len(data) > 0 {
		i := 0
		for i < len(data) && data[i] != '\n' {
			i++
		}
		if i < len(data) {
			i++ // включаем '\n'
		}
		lines = append(lines, data[:i])
		data = data[i:]
	}
	return lines
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("spill: mkdir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".spill-*.tmp")
	if err != nil {
		return fmt.Errorf("spill: create temp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("spill: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("spill: write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("spill: close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("spill: rename: %w", err)
	}
	return nil
}

// PeekBatch читает до limit валидных записей с текущего offset.
// consumed — граница после последней прочитанной строки (включая
// повреждённые строки, которые будут пропущены при Commit).
func (f *spillFile) PeekBatch(limit int) (recs []pendingRecord, consumed int64, err error) {
	if f == nil || limit <= 0 {
		return nil, 0, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncLocked()
	if f.size <= f.offset {
		return nil, 0, nil
	}

	file, err := os.Open(f.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			f.size, f.offset = 0, 0
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("spill: open for read: %w", err)
	}
	defer file.Close()
	if _, err := file.Seek(f.offset, io.SeekStart); err != nil {
		return nil, 0, fmt.Errorf("spill: seek: %w", err)
	}

	reader := bufio.NewReaderSize(file, 64*1024)
	for len(recs) < limit {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 0 && readErr != nil {
			break
		}
		consumed += int64(len(line))
		trimmed := strings.TrimSpace(string(line))
		if trimmed != "" {
			var rec pendingRecord
			if uerr := json.Unmarshal([]byte(trimmed), &rec); uerr == nil && rec.Kind != "" {
				recs = append(recs, rec)
			}
		}
		if readErr != nil {
			break
		}
	}
	return recs, consumed, nil
}

// Commit фиксирует обработку consumed байт и при необходимости компактит файл.
func (f *spillFile) Commit(consumed int64) error {
	if f == nil || consumed <= 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncLocked()
	f.offset += consumed
	if f.offset >= f.size {
		if err := os.Remove(f.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("spill: remove: %w", err)
		}
		f.offset, f.size = 0, 0
		return nil
	}
	if f.offset < f.size/2 {
		return nil
	}

	file, err := os.Open(f.path)
	if err != nil {
		return fmt.Errorf("spill: open for compact: %w", err)
	}
	if _, err := file.Seek(f.offset, io.SeekStart); err != nil {
		_ = file.Close()
		return fmt.Errorf("spill: seek for compact: %w", err)
	}
	rest, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		return fmt.Errorf("spill: read for compact: %w", err)
	}
	if err := writeFileAtomic(f.path, rest); err != nil {
		return err
	}
	f.offset, f.size = 0, int64(len(rest))
	return nil
}
