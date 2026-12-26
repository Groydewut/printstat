package app

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"printstat/internal/domain"
)

const exportTimeout = 2 * time.Minute

// ExportJobsCSV выгружает задания по фильтру (без пагинации) в CSV-файл.
// Путь выбирается нативным диалогом сохранения; отмена возвращает ("", nil).
func (b *Bindings) ExportJobsCSV(filter JobFilterDTO) (string, error) {
	svc, err := b.backend()
	if err != nil {
		return "", err
	}
	a := b.app
	f, err := a.jobFilter(filter)
	if err != nil {
		return "", err
	}
	f.Limit = 0
	f.Offset = 0

	exportCtx, cancel := context.WithTimeout(a.baseContext(), exportTimeout)
	jobs, err := svc.ListJobsForExport(exportCtx, f)
	cancel()
	if err != nil {
		return "", fmt.Errorf("не удалось получить задания для экспорта: %w", err)
	}
	if len(jobs) == 0 {
		return "", errors.New("нет заданий для экспорта")
	}

	dialogCtx := a.currentContext()
	if dialogCtx == nil {
		dialogCtx = context.Background()
	}
	path, err := a.saveDialogFn(dialogCtx, runtime.SaveDialogOptions{
		Title:           "Экспорт журнала заданий PrintStat",
		DefaultFilename: "printstat-jobs-" + a.now().In(a.loc).Format("20060102-150405") + ".csv",
		Filters: []runtime.FileFilter{
			{DisplayName: "CSV-файл (*.csv)", Pattern: "*.csv"},
		},
	})
	if err != nil {
		return "", fmt.Errorf("не удалось выбрать файл для экспорта: %w", err)
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	if filepath.Ext(path) == "" {
		path += ".csv"
	}
	if err := writeJobsCSVFile(path, jobs, a.loc); err != nil {
		return "", fmt.Errorf("не удалось сохранить CSV: %w", err)
	}
	a.log.Info().Str("path", path).Int("jobs", len(jobs)).Msg("app: журнал заданий экспортирован в CSV")
	return path, nil
}

// writeJobsCSVFile атомарно пишет CSV: сначала во временный файл в том же
// каталоге, затем переименовывает в целевой путь.
func writeJobsCSVFile(path string, jobs []domain.PrintJob, loc *time.Location) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".printstat-export-*.tmp")
	if err != nil {
		return fmt.Errorf("создать временный файл: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	bw := bufio.NewWriterSize(tmp, 64<<10)
	if err := writeJobsCSV(bw, jobs, loc); err != nil {
		cleanup()
		return err
	}
	if err := bw.Flush(); err != nil {
		cleanup()
		return fmt.Errorf("запись CSV: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("закрытие временного файла: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("переименование временного файла: %w", err)
	}
	return nil
}

// writeJobsCSV пишет CSV (UTF-8 BOM, разделитель ';', CRLF) — удобно открывать
// в русскоязычном Excel. Порядок колонок фиксирован.
func writeJobsCSV(w io.Writer, jobs []domain.PrintJob, loc *time.Location) error {
	if loc == nil {
		loc = time.Local
	}
	// BOM для корректного определения UTF-8 в Excel.
	if _, err := w.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return fmt.Errorf("запись BOM: %w", err)
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.UseCRLF = true

	header := []string{
		"Дата и время", "Документ", "Пользователь", "Принтер", "Статус",
		"Страниц", "Копий", "Всего страниц", "Цвет", "Размер (байт)",
		"Длительность (мс)", "Компьютер",
	}
	if err := cw.Write(header); err != nil {
		return fmt.Errorf("заголовок CSV: %w", err)
	}
	for _, j := range jobs {
		color := "Нет"
		if j.IsColor {
			color = "Да"
		}
		duration := ""
		if j.DurationMs != nil {
			duration = strconv.FormatInt(*j.DurationMs, 10)
		}
		row := []string{
			j.PrintedAt.In(loc).Format("2006-01-02 15:04:05"),
			j.DocumentName,
			j.UserName,
			j.PrinterName,
			j.Status,
			strconv.Itoa(j.Pages),
			strconv.Itoa(j.Copies),
			strconv.FormatInt(j.TotalPages, 10),
			color,
			strconv.FormatInt(j.SizeBytes, 10),
			duration,
			j.MachineName,
		}
		if err := cw.Write(row); err != nil {
			return fmt.Errorf("строка CSV: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("сброс CSV: %w", err)
	}
	return nil
}
