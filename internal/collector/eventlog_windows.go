//go:build windows

package collector

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"github.com/rs/zerolog"
	"golang.org/x/sys/windows"

	"printstat/internal/config"
)

var (
	modWevtapi                      = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtSubscribe                = modWevtapi.NewProc("EvtSubscribe")
	procEvtNext                     = modWevtapi.NewProc("EvtNext")
	procEvtRender                   = modWevtapi.NewProc("EvtRender")
	procEvtClose                    = modWevtapi.NewProc("EvtClose")
	procEvtCreateBookmark           = modWevtapi.NewProc("EvtCreateBookmark")
	procEvtOpenChannelConfig        = modWevtapi.NewProc("EvtOpenChannelConfig")
	procEvtGetChannelConfigProperty = modWevtapi.NewProc("EvtGetChannelConfigProperty")
)

const (
	evtSubscribeToFutureEvents      = 1
	evtSubscribeStartAtOldestRecord = 2
	evtSubscribeStartAfterBookmark  = 3
	evtRenderEventXml               = 1
	evtChannelConfigEnabled         = 0 // EVT_CHANNEL_CONFIG_PROPERTY_ID.EvtChannelConfigEnabled
	evtVarTypeBoolean               = 13
	eventBatchSize                  = 64
	signalWaitMillis                = 500
	waitTimeout                     = 258 // WAIT_TIMEOUT
)

// channelEnabled читает свойство EvtChannelConfigEnabled через wevtapi.
// EVT_VARIANT на amd64: Type (uint32) @0, union @8, Count @16, размер 24.
func channelEnabled(channel string) (bool, error) {
	chPtr, err := syscall.UTF16PtrFromString(channel)
	if err != nil {
		return false, err
	}
	h, _, callErr := procEvtOpenChannelConfig.Call(0, uintptr(unsafe.Pointer(chPtr)), 0)
	if h == 0 {
		return false, callErr
	}
	defer procEvtClose.Call(h)

	var buf [16]uint32 // 64 байта — с запасом под EVT_VARIANT
	var used uint32
	r, _, callErr := procEvtGetChannelConfigProperty.Call(
		h, evtChannelConfigEnabled, 0,
		uintptr(len(buf)*4), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)),
	)
	if r == 0 {
		return false, callErr
	}
	if buf[0] != evtVarTypeBoolean {
		return false, fmt.Errorf("unexpected EVT_VARIANT type %d", buf[0])
	}
	return buf[2] != 0, nil
}

// ensureChannelEnabled включает журнал PrintService, если он отключён.
// Для включения нужны права администратора; ошибка не фатальна.
func ensureChannelEnabled(ctx context.Context, cfg config.EventLogConfig, log zerolog.Logger) {
	enabled, err := channelEnabled(cfg.Channel)
	if err == nil && enabled {
		return
	}
	if !cfg.AutoEnable {
		if err != nil {
			log.Debug().Err(err).Str("channel", cfg.Channel).Msg("eventlog: не удалось проверить состояние журнала")
		}
		return
	}
	cmd := exec.CommandContext(ctx, "wevtutil.exe", "sl", cfg.Channel, "/e:true")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, cmdErr := cmd.CombinedOutput()
	if cmdErr != nil {
		log.Warn().Err(cmdErr).Str("channel", cfg.Channel).
			Str("output", string(out)).
			Msg("eventlog: не удалось включить журнал (нужны права администратора)")
		return
	}
	log.Info().Str("channel", cfg.Channel).Msg("eventlog: журнал включён")
}

// runEventLog — цикл подписки на журнал с переподключением.
// cache — общий кэш обогащения (805→307, Win32_PrintJob→307).
func runEventLog(ctx context.Context, cfg config.EventLogConfig, sink Sink, log zerolog.Logger, cache *enrichCache) {
	log = log.With().Str("source", "eventlog").Logger()

	ensureChannelEnabled(ctx, cfg, log)

	var lastRecordID int64
	if cfg.StartFrom == "bookmark" {
		if cfg.BookmarkFile == "" {
			log.Warn().Msg("eventlog: start_from=bookmark, но bookmark_file не задан; старт с текущего момента")
		} else if id, err := loadBookmark(cfg.BookmarkFile, cfg.Channel); err == nil {
			lastRecordID = id
			log.Info().Int64("record_id", id).Msg("eventlog: продолжение с сохранённого bookmark")
		} else if errors.Is(err, fs.ErrNotExist) {
			log.Info().Str("file", cfg.BookmarkFile).Msg("eventlog: bookmark не найден; старт с текущего момента")
		} else {
			log.Warn().Err(err).Str("file", cfg.BookmarkFile).Msg("eventlog: bookmark не прочитан; старт с текущего момента")
		}
	}

	proc := &eventProcessor{
		completedID: cfg.CompletedEventID,
		errorID:     cfg.ErrorEventID,
		cache:       cache,
		sink:        sink,
		log:         log,
	}
	limiter := newLogLimiter(time.Minute)

	for ctx.Err() == nil {
		err := subscribeOnce(ctx, cfg, proc, log, &lastRecordID)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			// Штатное завершение (например, отмена контекста).
			return
		}
		now := time.Now()
		if ok, suppressed := limiter.allow(err.Error(), now); ok {
			ev := log.Warn().Err(err).Dur("retry_in", cfg.ReconnectDelay)
			if suppressed > 0 {
				ev = ev.Int("suppressed", suppressed)
			}
			ev.Msg("eventlog: подписка недоступна, переподключение")
		}
		if !sleepCtx(ctx, cfg.ReconnectDelay) {
			return
		}
	}
}

// subscribeOnce создаёт pull-подписку EvtSubscribe и читает события до ошибки
// или отмены ctx. lastRecordID обновляется по мере обработки и используется
// для переподключения/сохранения закладки.
func subscribeOnce(ctx context.Context, cfg config.EventLogConfig, proc *eventProcessor, log zerolog.Logger, lastRecordID *int64) error {
	query := buildEventQuery(cfg.CompletedEventID, cfg.ErrorEventID)
	chPtr, err := syscall.UTF16PtrFromString(cfg.Channel)
	if err != nil {
		return err
	}
	qPtr, err := syscall.UTF16PtrFromString(query)
	if err != nil {
		return err
	}

	var (
		flags          uint32
		bookmarkHandle uintptr
	)
	if *lastRecordID > 0 {
		bmPtr, err := syscall.UTF16PtrFromString(bookmarkXML(cfg.Channel, *lastRecordID))
		if err != nil {
			return err
		}
		h, _, callErr := procEvtCreateBookmark.Call(uintptr(unsafe.Pointer(bmPtr)))
		if h == 0 {
			return fmt.Errorf("EvtCreateBookmark: %w", callErr)
		}
		bookmarkHandle = h
		flags = evtSubscribeStartAfterBookmark
		defer procEvtClose.Call(bookmarkHandle)
	} else if cfg.StartFrom == "oldest" {
		flags = evtSubscribeStartAtOldestRecord
	} else {
		flags = evtSubscribeToFutureEvents
	}

	// Авто-сброс (manualReset=0): сигнал потребляется ожиданием, поэтому
	// событие, пришедшее во время EvtNext, не будет потеряно.
	signal, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return fmt.Errorf("CreateEvent: %w", err)
	}
	defer windows.CloseHandle(signal)

	sub, _, callErr := procEvtSubscribe.Call(
		0,
		uintptr(signal),
		uintptr(unsafe.Pointer(chPtr)),
		uintptr(unsafe.Pointer(qPtr)),
		bookmarkHandle,
		0,
		0,
		uintptr(flags),
	)
	if sub == 0 {
		return fmt.Errorf("EvtSubscribe(%s): %w", cfg.Channel, callErr)
	}
	defer procEvtClose.Call(sub)

	log.Info().Str("channel", cfg.Channel).Str("start_from", cfg.StartFrom).Msg("eventlog: подписка активна")

	var batch [eventBatchSize]uintptr
	drain := func() error {
		dirty := false
		defer func() {
			if dirty && cfg.StartFrom == "bookmark" && cfg.BookmarkFile != "" {
				if err := saveBookmark(cfg.BookmarkFile, cfg.Channel, *lastRecordID); err != nil {
					log.Warn().Err(err).Str("file", cfg.BookmarkFile).Msg("eventlog: не удалось сохранить bookmark")
				}
			}
		}()
		for {
			if ctx.Err() != nil {
				return nil
			}
			var returned uint32
			r, _, nextErr := procEvtNext.Call(
				sub, eventBatchSize, uintptr(unsafe.Pointer(&batch[0])),
				0, 0, uintptr(unsafe.Pointer(&returned)),
			)
			if r == 0 {
				if isNoMoreEvents(nextErr) {
					return nil
				}
				return fmt.Errorf("EvtNext: %w", nextErr)
			}
			if returned == 0 {
				return nil
			}
			for i := uint32(0); i < returned && int(i) < len(batch); i++ {
				h := batch[i]
				xmlText, rerr := renderEventXML(h)
				procEvtClose.Call(h)
				if rerr != nil {
					log.Warn().Err(rerr).Msg("eventlog: не удалось прочитать XML события")
					continue
				}
				raw, perr := parseEventXML(xmlText)
				if perr != nil {
					log.Warn().Err(perr).Msg("eventlog: некорректное событие пропущено")
					continue
				}
				if raw.RecordID > *lastRecordID {
					*lastRecordID = raw.RecordID
					dirty = true
				}
				proc.handle(raw)
			}
		}
	}

	// Забираем события, уже доступные к моменту подписки (start_from=oldest
	// или продолжение с bookmark), затем ждём сигналов.
	if err := drain(); err != nil {
		return err
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		waitRes, waitErr := windows.WaitForSingleObject(signal, signalWaitMillis)
		if waitErr != nil {
			return fmt.Errorf("WaitForSingleObject: %w", waitErr)
		}
		if waitRes == waitTimeout {
			continue
		}
		if waitRes != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("WaitForSingleObject: unexpected result %#x", waitRes)
		}
		if err := drain(); err != nil {
			return err
		}
	}
}

func isNoMoreEvents(err error) bool {
	// ERROR_NO_MORE_ITEMS — штатное завершение выборки: событий больше нет.
	return errors.Is(err, windows.ERROR_NO_MORE_ITEMS)
}

// renderEventXML рендерит событие в XML (EvtRenderEventXml).
func renderEventXML(h uintptr) (string, error) {
	var used, propCount uint32
	r, _, callErr := procEvtRender.Call(
		0, h, evtRenderEventXml, 0, 0,
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&propCount)),
	)
	if r == 0 && used == 0 {
		return "", fmt.Errorf("EvtRender(size): %w", callErr)
	}
	if used == 0 {
		return "", errors.New("EvtRender: empty buffer size")
	}
	buf := make([]uint16, used/2+1)
	r, _, callErr = procEvtRender.Call(
		0, h, evtRenderEventXml,
		uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&propCount)),
	)
	if r == 0 {
		return "", fmt.Errorf("EvtRender: %w", callErr)
	}
	n := int(used / 2)
	if n > len(buf) {
		n = len(buf)
	}
	return syscall.UTF16ToString(buf[:n]), nil
}
