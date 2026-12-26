//go:build windows

package collector

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"github.com/rs/zerolog"
	"golang.org/x/sys/windows"

	"printstat/internal/config"
)

var (
	modWevtapi                      = windows.NewLazySystemDLL("wevtapi.dll")
	modShell32                      = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW             = modShell32.NewProc("ShellExecuteExW")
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
	eventBatchSize                  = 64
	signalWaitMillis                = 500
	waitTimeout                     = 258 // WAIT_TIMEOUT
	channelCheckInterval            = 3 * time.Second

	seeMaskNoCloseProcess = 0x00000040
	seeMaskFlagNoUI       = 0x00000400
	swHide                = 0
)

// errChannelDisabled — журнал был отключён во время активной подписки.
var errChannelDisabled = errors.New("event log channel is disabled")

// queryChannelEnabled читает свойство EvtChannelConfigEnabled через wevtapi.
func queryChannelEnabled(channel string) (bool, error) {
	chPtr, err := syscall.UTF16PtrFromString(channel)
	if err != nil {
		return false, err
	}
	h, _, callErr := procEvtOpenChannelConfig.Call(0, uintptr(unsafe.Pointer(chPtr)), 0)
	if h == 0 {
		return false, callErr
	}
	defer procEvtClose.Call(h)

	var buf [64]byte
	var used uint32
	r, _, callErr := procEvtGetChannelConfigProperty.Call(
		h, evtChannelConfigEnabled, 0,
		uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)),
	)
	if r == 0 {
		return false, callErr
	}
	return parseBoolVariant(buf[:], used)
}

// shellExecuteInfo — SHELLEXECUTEINFOW (упаковка совпадает с Windows SDK).
type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

// requestChannelEnable запускает wevtutil sl <channel> /e:true через UAC
// (ShellExecuteExW verb=runas) и ждёт завершения процесса.
func requestChannelEnable(ctx context.Context, channel string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sysDir, err := windows.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("GetSystemDirectory: %w", err)
	}
	exePath := filepath.Join(sysDir, "wevtutil.exe")

	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	params := "sl " + windows.EscapeArg(channel) + " /e:true"
	paramsPtr, err := syscall.UTF16PtrFromString(params)
	if err != nil {
		return err
	}

	info := shellExecuteInfo{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
		fMask:        seeMaskNoCloseProcess | seeMaskFlagNoUI,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}
	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return fmt.Errorf("%w: %v", errEventLogCancelled, callErr)
		}
		return fmt.Errorf("ShellExecuteExW(runas): %w", callErr)
	}
	if info.hProcess == 0 {
		return errors.New("ShellExecuteExW: process handle is empty")
	}
	defer windows.CloseHandle(info.hProcess)

	for {
		res, waitErr := windows.WaitForSingleObject(info.hProcess, 200)
		if waitErr != nil {
			return fmt.Errorf("WaitForSingleObject: %w", waitErr)
		}
		if res == windows.WAIT_OBJECT_0 {
			break
		}
		if res != waitTimeout {
			return fmt.Errorf("WaitForSingleObject: unexpected result %#x", res)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	var exitCode uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &exitCode); err != nil {
		return fmt.Errorf("GetExitCodeProcess: %w", err)
	}
	if exitCode != 0 {
		return fmt.Errorf("wevtutil sl %s /e:true завершился с кодом %d", channel, exitCode)
	}
	return nil
}

// runEventLog — цикл подписки на журнал с переподключением и контролем
// состояния канала. cache — общий кэш обогащения (800/801/805→307, WMI→307).
func runEventLog(ctx context.Context, cfg config.EventLogConfig, sink Sink, log zerolog.Logger, cache *enrichCache, mgr *eventLogManager) {
	log = log.With().Str("source", "eventlog").Logger()

	if mgr != nil {
		if mgr.claimAutoAttempt() {
			if err := mgr.Enable(ctx, true); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Bool("auto", true).Str("channel", cfg.Channel).
					Msg("eventlog: не удалось включить журнал")
			}
		} else if _, err := mgr.Check(); err != nil && ctx.Err() == nil {
			log.Warn().Err(err).Str("channel", cfg.Channel).
				Msg("eventlog: не удалось проверить состояние журнала")
		}
	}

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
		if mgr != nil {
			enabled, err := mgr.Check()
			if err != nil {
				now := time.Now()
				if ok, suppressed := limiter.allow("check:"+err.Error(), now); ok {
					ev := log.Warn().Err(err).Str("channel", cfg.Channel).Dur("retry_in", cfg.ReconnectDelay)
					if suppressed > 0 {
						ev = ev.Int("suppressed", suppressed)
					}
					ev.Msg("eventlog: не удалось проверить состояние журнала")
				}
			} else if !enabled {
				// Журнал отключён: не создаём подписку и не пишем «подписка активна»;
				// ждём включения (кнопкой в UI или вручную) и перепроверяем канал.
				if !mgr.wait(ctx, cfg.ReconnectDelay) {
					return
				}
				continue
			}
		}

		err := subscribeOnce(ctx, cfg, proc, log, &lastRecordID, mgr)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			// Штатное завершение (например, отмена контекста).
			return
		}
		if errors.Is(err, errChannelDisabled) {
			log.Info().Str("channel", cfg.Channel).Msg("eventlog: журнал отключён, подписка приостановлена")
			continue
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
func subscribeOnce(ctx context.Context, cfg config.EventLogConfig, proc *eventProcessor, log zerolog.Logger, lastRecordID *int64, mgr *eventLogManager) error {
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

	if mgr != nil {
		mgr.setSubscribed(true)
		defer mgr.setSubscribed(false)
	}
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
	lastCheck := time.Now()
	for {
		if ctx.Err() != nil {
			return nil
		}
		waitRes, waitErr := windows.WaitForSingleObject(signal, signalWaitMillis)
		if waitErr != nil {
			return fmt.Errorf("WaitForSingleObject: %w", waitErr)
		}
		if waitRes == waitTimeout {
			if mgr != nil && time.Since(lastCheck) >= channelCheckInterval {
				lastCheck = time.Now()
				if enabled, err := mgr.Check(); err == nil && !enabled {
					return errChannelDisabled
				}
			}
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
