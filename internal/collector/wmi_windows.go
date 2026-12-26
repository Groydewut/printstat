//go:build windows

package collector

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"github.com/rs/zerolog"

	"printstat/internal/config"
)

const (
	queryPrinters      = "SELECT Name, PortName, DriverName, Default, Network, WorkOffline, PrinterStatus, DetectedErrorState FROM Win32_Printer"
	queryPrintJobs     = "SELECT Name, JobId, Color, Owner FROM Win32_PrintJob"
	querySpoolerQueues = "SELECT Name, Jobs, JobsSpooling, JobErrors, TotalJobsPrinted, TotalPagesPrinted FROM Win32_PerfFormattedData_Spooler_PrintQueue"

	wbemNamespace = `root\CIMV2`
)

// comInit инициализирует COM в многопоточной модели (MTA) на текущей
// OS-нити. Возвращает функцию освобождения; S_FALSE (COM уже был
// инициализирован на этой нити) считается успехом без CoUninitialize.
func comInit() (func(), error) {
	err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	if err == nil {
		return ole.CoUninitialize, nil
	}
	var oleErr *ole.OleError
	if errors.As(err, &oleErr) && oleErr.Code() == 1 { // S_FALSE
		return func() {}, nil
	}
	return nil, err
}

// takeDispatch извлекает *ole.IDispatch из VARIANT, оставляя вызывающему
// собственную ссылку (AddRef/QueryInterface), и освобождает сам VARIANT.
func takeDispatch(v *ole.VARIANT) (*ole.IDispatch, error) {
	if v == nil {
		return nil, errors.New("empty variant")
	}
	defer func() { _ = v.Clear() }()
	switch v.VT {
	case ole.VT_DISPATCH:
		d := v.ToIDispatch()
		if d == nil {
			return nil, errors.New("null IDispatch")
		}
		d.AddRef()
		return d, nil
	case ole.VT_UNKNOWN:
		u := v.ToIUnknown()
		if u == nil {
			return nil, errors.New("null IUnknown")
		}
		return u.QueryInterface(ole.IID_IDispatch)
	default:
		return nil, fmt.Errorf("unexpected variant type %d", v.VT)
	}
}

// wmiSession — активное подключение к пространству имён WMI (root\CIMV2).
// Используется только из выделенной OS-нити (горутины WMI).
type wmiSession struct {
	services *ole.IDispatch
}

func (s *wmiSession) Close() {
	if s == nil || s.services == nil {
		return
	}
	s.services.Release()
	s.services = nil
}

func openWMISession() (*wmiSession, error) {
	unk, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return nil, fmt.Errorf("CreateObject(SWbemLocator): %w", err)
	}
	locator, err := unk.QueryInterface(ole.IID_IDispatch)
	unk.Release()
	if err != nil {
		return nil, fmt.Errorf("SWbemLocator.QueryInterface: %w", err)
	}
	defer locator.Release()

	res, err := oleutil.CallMethod(locator, "ConnectServer", nil, wbemNamespace)
	if err != nil {
		if res != nil {
			_ = res.Clear()
		}
		return nil, fmt.Errorf("ConnectServer(%s): %w", wbemNamespace, err)
	}
	services, err := takeDispatch(res)
	if err != nil {
		return nil, fmt.Errorf("ConnectServer(%s): %w", wbemNamespace, err)
	}
	return &wmiSession{services: services}, nil
}

// forEach выполняет WQL-запрос и вызывает fn для каждого объекта результата.
// fn не должен сохранять переданный *ole.IDispatch после возврата.
func (s *wmiSession) forEach(query string, fn func(obj *ole.IDispatch)) error {
	res, err := oleutil.CallMethod(s.services, "ExecQuery", query)
	if err != nil {
		if res != nil {
			_ = res.Clear()
		}
		return fmt.Errorf("ExecQuery: %w", err)
	}
	enum, err := takeDispatch(res)
	if err != nil {
		return fmt.Errorf("ExecQuery: %w", err)
	}
	defer enum.Release()

	return oleutil.ForEach(enum, func(v *ole.VARIANT) error {
		obj, err := takeDispatch(v)
		if err != nil {
			return nil // элемент без IDispatch — пропускаем
		}
		defer obj.Release()
		fn(obj)
		return nil
	})
}

// --- чтение свойств WMI-объектов (безопасно к VT_NULL/VT_EMPTY и ошибкам) ---

func wmiGet(obj *ole.IDispatch, prop string) (*ole.VARIANT, bool) {
	v, err := oleutil.GetProperty(obj, prop)
	if err != nil || v == nil {
		if v != nil {
			_ = v.Clear()
		}
		return nil, false
	}
	return v, true
}

func wmiString(obj *ole.IDispatch, prop string) string {
	v, ok := wmiGet(obj, prop)
	if !ok {
		return ""
	}
	defer func() { _ = v.Clear() }()
	switch x := v.Value().(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

func wmiInt64(obj *ole.IDispatch, prop string) int64 {
	v, ok := wmiGet(obj, prop)
	if !ok {
		return 0
	}
	defer func() { _ = v.Clear() }()
	switch x := v.Value().(type) {
	case int8:
		return int64(x)
	case uint8:
		return int64(x)
	case int16:
		return int64(x)
	case uint16:
		return int64(x)
	case int32:
		return int64(x)
	case uint32:
		return int64(x)
	case int64:
		return x
	case uint64:
		if x > 1<<62 {
			return 0
		}
		return int64(x)
	case int:
		return int64(x)
	case uint:
		return int64(x)
	case float64:
		return int64(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.ParseInt(s, 0, 64); err == nil {
			return n
		}
		if n, err := strconv.ParseUint(s, 0, 64); err == nil && n <= 1<<62 {
			return int64(n)
		}
	}
	return 0
}

func wmiUint32(obj *ole.IDispatch, prop string) uint32 {
	n := wmiInt64(obj, prop)
	if n <= 0 {
		return 0
	}
	if n > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(n)
}

func wmiBool(obj *ole.IDispatch, prop string) bool {
	v, ok := wmiGet(obj, prop)
	if !ok {
		return false
	}
	defer func() { _ = v.Clear() }()
	switch x := v.Value().(type) {
	case bool:
		return x
	case int8:
		return x != 0
	case uint8:
		return x != 0
	case int16:
		return x != 0
	case uint16:
		return x != 0
	case int32:
		return x != 0
	case uint32:
		return x != 0
	case int64:
		return x != 0
	case uint64:
		return x != 0
	case int:
		return x != 0
	case uint:
		return x != 0
	case string:
		s := strings.TrimSpace(x)
		if strings.EqualFold(s, "true") || strings.EqualFold(s, "yes") || s == "1" {
			return true
		}
	}
	return false
}

// --- поллер WMI ---

type wmiRunner struct {
	cfg     config.CollectorConfig
	sink    Sink
	log     zerolog.Logger
	reg     *printerRegistry
	cache   *enrichCache
	tracker *statusTracker
	spooler *spoolerTracker

	session *wmiSession

	printerLim *logLimiter
	jobsLim    *logLimiter
	spoolerLim *logLimiter
}

// runWMI — выделенная горутина для COM/WMI: LockOSThread + CoInitializeEx(MTA).
// Все COM-вызовы (Win32_Printer, Win32_PrintJob, счётчики спулера) идут
// только из этой OS-нити.
func runWMI(ctx context.Context, cfg config.CollectorConfig, sink Sink, log zerolog.Logger, reg *printerRegistry, cache *enrichCache) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	log = log.With().Str("source", "wmi").Logger()
	release, err := comInit()
	if err != nil {
		log.Error().Err(err).Msg("wmi: COM не инициализирован; опрос WMI отключён")
		return
	}
	defer release()

	r := &wmiRunner{
		cfg:        cfg,
		sink:       sink,
		log:        log,
		reg:        reg,
		cache:      cache,
		tracker:    newStatusTracker(cfg.StatusStaleAfter),
		spooler:    newSpoolerTracker(),
		printerLim: newLogLimiter(time.Minute),
		jobsLim:    newLogLimiter(time.Minute),
		spoolerLim: newLogLimiter(time.Minute),
	}
	defer func() {
		if r.session != nil {
			r.session.Close()
		}
	}()
	r.loop(ctx)
}

func (r *wmiRunner) loop(ctx context.Context) {
	printerT := time.NewTimer(0)
	defer printerT.Stop()
	jobsT := time.NewTimer(0)
	defer jobsT.Stop()
	spoolerT := time.NewTimer(0)
	defer spoolerT.Stop()

	var jobsC <-chan time.Time
	if r.cfg.PrintJobs.Enabled {
		jobsC = jobsT.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-printerT.C:
			r.pollPrinters()
			printerT.Reset(r.cfg.PrintersPollInterval)
		case <-jobsC:
			r.pollPrintJobs()
			jobsT.Reset(r.cfg.PrintJobs.PollInterval)
		case <-spoolerT.C:
			r.pollSpooler()
			spoolerT.Reset(r.cfg.SpoolerPollInterval)
		}
	}
}

// withSession выполняет fn на активной WMI-сессии; при ошибке сессия
// закрывается, чтобы следующий опрос переподключился.
func (r *wmiRunner) withSession(fn func(s *wmiSession) error) error {
	if r.session == nil {
		s, err := openWMISession()
		if err != nil {
			return err
		}
		r.session = s
	}
	if err := fn(r.session); err != nil {
		r.session.Close()
		r.session = nil
		return err
	}
	return nil
}

func (r *wmiRunner) pollPrinters() {
	now := time.Now()
	states := make([]PrinterState, 0, 8)
	err := r.withSession(func(s *wmiSession) error {
		return s.forEach(queryPrinters, func(obj *ole.IDispatch) {
			props := printerProps{
				Name:               wmiString(obj, "Name"),
				PortName:           wmiString(obj, "PortName"),
				DriverName:         wmiString(obj, "DriverName"),
				IsDefault:          wmiBool(obj, "Default"),
				Network:            wmiBool(obj, "Network"),
				WorkOffline:        wmiBool(obj, "WorkOffline"),
				PrinterStatus:      wmiUint32(obj, "PrinterStatus"),
				DetectedErrorState: wmiUint32(obj, "DetectedErrorState"),
			}
			if st, ok := buildPrinterState(props, now); ok {
				states = append(states, st)
			}
		})
	})
	if err != nil {
		warnPollError(r.log, r.printerLim, "wmi: опрос Win32_Printer не удался", err, now)
		for _, st := range r.tracker.Fail(now) {
			r.sink.OnPrinter(st)
		}
		return
	}
	r.printerLim.reset()

	ips := make(map[string]string)
	for _, st := range states {
		if st.IPAddress != "" {
			ips[st.Name] = st.IPAddress
		}
	}
	r.reg.replace(ips)

	for _, st := range r.tracker.Observe(states, now) {
		r.sink.OnPrinter(st)
	}
}

func (r *wmiRunner) pollPrintJobs() {
	if r.cache == nil {
		return
	}
	now := time.Now()
	err := r.withSession(func(s *wmiSession) error {
		return s.forEach(queryPrintJobs, func(obj *ole.IDispatch) {
			name := wmiString(obj, "Name")
			jobID := int64(wmiUint32(obj, "JobId"))
			printer, id := parseWin32PrintJobName(name, jobID)
			if printer == "" || id <= 0 {
				return
			}
			color, colorKnown := parseColorValue(wmiString(obj, "Color"))
			owner := wmiString(obj, "Owner")
			if !colorKnown && owner == "" {
				return
			}
			r.cache.putSpool(printer, id, spoolInfo{
				IsColor:    color,
				ColorKnown: colorKnown,
				UserName:   owner,
				ObservedAt: now,
			})
		})
	})
	if err != nil {
		warnPollError(r.log, r.jobsLim, "wmi: опрос Win32_PrintJob не удался", err, now)
		return
	}
	r.jobsLim.reset()
}

func (r *wmiRunner) pollSpooler() {
	now := time.Now()
	snaps := make([]SpoolerSnapshot, 0, 8)
	err := r.withSession(func(s *wmiSession) error {
		return s.forEach(querySpoolerQueues, func(obj *ole.IDispatch) {
			snaps = append(snaps, SpoolerSnapshot{
				Name:              wmiString(obj, "Name"),
				Jobs:              wmiInt64(obj, "Jobs"),
				JobsSpooling:      wmiInt64(obj, "JobsSpooling"),
				JobErrors:         wmiInt64(obj, "JobErrors"),
				TotalJobsPrinted:  wmiInt64(obj, "TotalJobsPrinted"),
				TotalPagesPrinted: wmiInt64(obj, "TotalPagesPrinted"),
			})
		})
	})
	if err != nil {
		warnPollError(r.log, r.spoolerLim, "wmi: опрос счётчиков спулера не удался", err, now)
		return
	}
	r.spoolerLim.reset()

	for _, u := range r.spooler.Apply(snaps, now) {
		r.sink.OnSpooler(u)
	}
}
