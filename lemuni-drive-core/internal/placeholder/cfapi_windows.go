//go:build windows && (amd64 || arm64)

package placeholder

// Cloud Files API（cldapi.dll）同步根实现。
//
// 流程：
//  1. CfRegisterSyncRoot 注册同步根（幂等，带 UPDATE 标志），策略：按需下载（PROGRESSIVE 渐进式）、目录按需填充（FULL）、
//     跟踪全部同步状态。
//  2. CfConnectSyncRoot 注册回调：
//     FETCH_DATA          打开占位文件读取时按需下载（经 engine.FS.Open 区间读取，CfExecute TRANSFER_DATA 分块回传）；
//     CANCEL_FETCH_DATA   取消进行中的下载；
//     FETCH_PLACEHOLDERS  第一次进入目录时列出远端目录并创建占位（TRANSFER_PLACEHOLDERS）；
//     NOTIFY_DELETE       本地删除前先删远端（进回收站），远端失败则拒绝本地删除；
//     NOTIFY_RENAME       本地改名 / 移动前先在远端改名，移出同步根视为删除。
//  3. 目录监视（ReadDirectoryChangesW）发现本地新建 / 修改的文件，2 秒无新改动后上传，再转换为占位并标记为已同步。
//  4. 释放空间：CfSetPinState(UNPINNED) + CfDehydratePlaceholder；始终保留：CfSetPinState(PINNED) + CfHydratePlaceholder。
//
// 结构体布局按 x64 / ARM64 的 MSVC 规则（与 Go 的自然对齐一致），所以本文件只在 amd64 / arm64 上编译。
// 资源管理器的导航窗格入口与右键菜单需要 StorageProviderSyncRootManager（WinRT），由 Windows 客户端注册。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	cldapi                     = windows.NewLazySystemDLL("cldapi.dll")
	procCfRegisterSyncRoot     = cldapi.NewProc("CfRegisterSyncRoot")
	procCfUnregisterSyncRoot   = cldapi.NewProc("CfUnregisterSyncRoot")
	procCfConnectSyncRoot      = cldapi.NewProc("CfConnectSyncRoot")
	procCfDisconnectSyncRoot   = cldapi.NewProc("CfDisconnectSyncRoot")
	procCfExecute              = cldapi.NewProc("CfExecute")
	procCfSetPinState          = cldapi.NewProc("CfSetPinState")
	procCfDehydratePlaceholder = cldapi.NewProc("CfDehydratePlaceholder")
	procCfHydratePlaceholder   = cldapi.NewProc("CfHydratePlaceholder")
	procCfConvertToPlaceholder = cldapi.NewProc("CfConvertToPlaceholder")
	procCfSetInSyncState       = cldapi.NewProc("CfSetInSyncState")
	procCfGetPlaceholderInfo   = cldapi.NewProc("CfGetPlaceholderInfo")
)

// ---- 常量（cfapi.h） ----

const (
	cfCallbackFetchData         = 0
	cfCallbackCancelFetchData   = 2
	cfCallbackFetchPlaceholders = 3
	cfCallbackNotifyDelete      = 9
	cfCallbackNotifyRename      = 11
	cfCallbackNone              = 0xffffffff

	opTransferData         = 0
	opTransferPlaceholders = 4
	opAckDelete            = 6
	opAckRename            = 7

	cfHydrationProgressive    = 1
	cfPopulationFull          = 2
	cfInSyncTrackAll          = 0x00ffffff
	cfRegisterFlagUpdate      = 1
	cfConnectRequireFullPath  = 4
	cfConnectRequireProcInfo  = 2
	cfPlaceholderMarkInSync   = 2
	cfConvertMarkInSync       = 1
	cfInSyncStateNotInSync    = 0
	cfInSyncStateInSync       = 1
	cfPinPinned               = 1
	cfPinUnpinned             = 2
	cfSetPinRecurse           = 1
	cfRenameTargetInScope     = 4
	cfRenameSourceInScope     = 2
	cfPlaceholderInfoBasic    = 0
	statusUnsuccessful        = int32(-1073741823) // 0xC0000001
	statusCloudFileUnsuccess  = int32(-1073688808) // 0xC000CF18 STATUS_CLOUD_FILE_UNSUCCESSFUL
	fileAttrRecallOnDataAcces = 0x00400000
	transferChunk             = 1 << 20
)

// providerID 是 LemuniDrive 的同步提供者 GUID（固定值）。
var providerID = windows.GUID{Data1: 0x6c656d75, Data2: 0x6e69, Data3: 0x4472, Data4: [8]byte{0x69, 0x76, 0x65, 0x2d, 0x63, 0x66, 0x61, 0x70}}

// ---- 结构体（x64 / ARM64 布局） ----

type cfSyncRegistration struct {
	StructSize             uint32
	ProviderName           *uint16
	ProviderVersion        *uint16
	SyncRootIdentity       uintptr
	SyncRootIdentityLength uint32
	FileIdentity           uintptr
	FileIdentityLength     uint32
	ProviderID             windows.GUID
}

type cfSyncPolicies struct {
	StructSize            uint32
	HydrationPrimary      uint16
	HydrationModifier     uint16
	PopulationPrimary     uint16
	PopulationModifier    uint16
	InSync                uint32
	HardLink              uint32
	PlaceholderManagement uint32
}

type cfCallbackRegistration struct {
	Type     uint32
	Callback uintptr
}

type cfCallbackInfo struct {
	StructSize             uint32
	ConnectionKey          int64
	CallbackContext        uintptr
	VolumeGUIDName         *uint16
	VolumeDosName          *uint16
	VolumeSerialNumber     uint32
	SyncRootFileID         int64
	SyncRootIdentity       uintptr
	SyncRootIdentityLength uint32
	FileID                 int64
	FileSize               int64
	FileIdentity           uintptr
	FileIdentityLength     uint32
	NormalizedPath         *uint16
	TransferKey            int64
	PriorityHint           uint8
	CorrelationVector      uintptr
	ProcessInfo            uintptr
	RequestKey             int64
}

// cfCallbackParams 是 CF_CALLBACK_PARAMETERS 的头部；联合体从偏移 8 开始，按回调类型转换成下面的具体结构。
type cfCallbackParams struct {
	ParamSize uint32
	_         uint32
}

type cfFetchDataParams struct {
	ParamSize          uint32
	_                  uint32
	Flags              uint32
	RequiredFileOffset int64
	RequiredLength     int64
	OptionalFileOffset int64
	OptionalLength     int64
}

type cfFetchPlaceholdersParams struct {
	ParamSize uint32
	_         uint32
	Flags     uint32
	Pattern   *uint16
}

type cfDeleteParams struct {
	ParamSize uint32
	_         uint32
	Flags     uint32
}

type cfRenameParams struct {
	ParamSize  uint32
	_          uint32
	Flags      uint32
	TargetPath *uint16
}

type cfOperationInfo struct {
	StructSize        uint32
	Type              uint32
	ConnectionKey     int64
	TransferKey       int64
	CorrelationVector uintptr
	SyncStatus        uintptr
	RequestKey        int64
}

type cfOpTransferData struct {
	ParamSize        uint32
	_                uint32
	Flags            uint32
	CompletionStatus int32
	Buffer           uintptr
	Offset           int64
	Length           int64
}

type cfOpTransferPlaceholders struct {
	ParamSize             uint32
	_                     uint32
	Flags                 uint32
	CompletionStatus      int32
	PlaceholderTotalCount int64
	PlaceholderArray      *cfPlaceholderCreateInfo
	PlaceholderCount      uint32
	EntriesProcessed      uint32
}

type cfOpAck struct {
	ParamSize        uint32
	_                uint32
	Flags            uint32
	CompletionStatus int32
}

type cfFsMetadata struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	FileSize       int64
}

type cfPlaceholderCreateInfo struct {
	RelativeFileName   *uint16
	FsMetadata         cfFsMetadata
	FileIdentity       uintptr
	FileIdentityLength uint32
	Flags              uint32
	Result             int32
	CreateUsn          int64
}

type cfPlaceholderBasicInfo struct {
	PinState           uint32
	InSyncState        uint32
	FileID             int64
	SyncRootFileID     int64
	FileIdentityLength uint32
	FileIdentity       [4096]byte
}

func init() {
	// 布局自检：与 cfapi.h 在 x64 / ARM64 上的大小一致，不一致说明结构体写错了，宁可不启用也不能写坏内存。
	if unsafe.Sizeof(cfPlaceholderCreateInfo{}) != 88 || unsafe.Sizeof(cfOperationInfo{}) != 48 ||
		unsafe.Sizeof(cfOpTransferData{}) != 40 || unsafe.Sizeof(cfOpTransferPlaceholders{}) != 40 ||
		unsafe.Offsetof(cfFetchDataParams{}.RequiredFileOffset) != 16 || unsafe.Offsetof(cfCallbackInfo{}.NormalizedPath) != 104 ||
		unsafe.Offsetof(cfCallbackInfo{}.RequestKey) != 144 ||
		unsafe.Sizeof(cfSyncRegistration{}) != 72 || unsafe.Sizeof(cfSyncPolicies{}) != 24 || unsafe.Offsetof(cfPlaceholderBasicInfo{}.FileIdentity) != 28 {
		layoutBroken = true
	}
}

var layoutBroken bool

func hr(op string, r1 uintptr) error {
	if int32(r1) >= 0 {
		return nil
	}
	return fmt.Errorf("%s 失败（HRESULT 0x%08X）", op, uint32(r1))
}

// ---- 全局回调与连接表 ----

var (
	roots   sync.Map // uintptr 上下文 → *SyncRoot
	nextCtx atomic.Uintptr

	cbOnce              sync.Once
	cbFetchData         uintptr
	cbCancelFetchData   uintptr
	cbFetchPlaceholders uintptr
	cbNotifyDelete      uintptr
	cbNotifyRename      uintptr
)

func initCallbacks() {
	cbOnce.Do(func() {
		// windows.NewCallback 数量有限且不能释放，只创建一次，按 CallbackContext 分发到具体同步根。
		cbFetchData = windows.NewCallback(func(info *cfCallbackInfo, params *cfCallbackParams) uintptr {
			if s := rootOf(info); s != nil {
				s.onFetchData(info, (*cfFetchDataParams)(unsafe.Pointer(params)))
			}
			return 0
		})
		cbCancelFetchData = windows.NewCallback(func(info *cfCallbackInfo, params *cfCallbackParams) uintptr {
			if s := rootOf(info); s != nil {
				s.onCancelFetch(info)
			}
			return 0
		})
		cbFetchPlaceholders = windows.NewCallback(func(info *cfCallbackInfo, params *cfCallbackParams) uintptr {
			if s := rootOf(info); s != nil {
				s.onFetchPlaceholders(info, (*cfFetchPlaceholdersParams)(unsafe.Pointer(params)))
			}
			return 0
		})
		cbNotifyDelete = windows.NewCallback(func(info *cfCallbackInfo, params *cfCallbackParams) uintptr {
			if s := rootOf(info); s != nil {
				s.onNotifyDelete(info, (*cfDeleteParams)(unsafe.Pointer(params)))
			}
			return 0
		})
		cbNotifyRename = windows.NewCallback(func(info *cfCallbackInfo, params *cfCallbackParams) uintptr {
			if s := rootOf(info); s != nil {
				s.onNotifyRename(info, (*cfRenameParams)(unsafe.Pointer(params)))
			}
			return 0
		})
	})
}

func rootOf(info *cfCallbackInfo) *SyncRoot {
	v, ok := roots.Load(info.CallbackContext)
	if !ok {
		return nil
	}
	return v.(*SyncRoot)
}

// ---- SyncRoot ----

// SyncRoot 是一个已连接的同步根。
type SyncRoot struct {
	opt     Options
	path    string // 本机绝对路径
	volRel  string // 去掉盘符的路径（与回调里的 NormalizedPath 对应），小写比较
	source  string
	log     *slog.Logger
	ctxID   uintptr
	connKey int64
	table   []cfCallbackRegistration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	fetches    map[int64]context.CancelFunc // TransferKey → 取消
	pending    map[string]*time.Timer       // 本地待上传
	hydrations atomic.Int64
	uploads    atomic.Int64
	lastErr    string
	since      time.Time
	dirHandle  windows.Handle
	connected  bool
	// pinBusy 是正在按固定 / 取消固定属性下载或释放的本机路径（避免同一文件重复处理）。
	pinBusy sync.Map
}

// Supported 报告本机是否支持 Cloud Files API。
func Supported() error {
	if layoutBroken {
		return errors.New("Cloud Files 结构体布局自检失败，已禁用占位功能")
	}
	if err := cldapi.Load(); err != nil {
		return ErrUnsupported
	}
	return nil
}

// DefaultPath 返回默认同步根目录 %USERPROFILE%\LemuniDrive\<名字>。
func DefaultPath(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "LemuniDrive", name), nil
}

// Start 注册并连接同步根。目录不存在会创建；已存在的普通文件在第一次扫描时上传并转换为占位。
func Start(ctx context.Context, opt Options) (*SyncRoot, error) {
	if err := validateID(opt.ID); err != nil {
		return nil, err
	}
	if err := Supported(); err != nil {
		return nil, err
	}
	if opt.FS == nil || opt.Principal == nil {
		return nil, errors.New("placeholder: 缺少 FS 或身份")
	}
	src, err := vfs.CleanPath(opt.Source)
	if err != nil {
		return nil, err
	}
	if opt.Name == "" {
		opt.Name = opt.ID
	}
	if opt.Path == "" {
		if opt.Path, err = DefaultPath(opt.Name); err != nil {
			return nil, err
		}
	}
	if opt.ProviderName == "" {
		opt.ProviderName = "LemuniDrive"
	}
	if opt.ProviderVersion == "" {
		opt.ProviderVersion = "1.0"
	}
	if opt.UploadDelay <= 0 {
		opt.UploadDelay = 2 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	abs, err := filepath.Abs(opt.Path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("创建同步根目录失败: %w", err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	s := &SyncRoot{
		opt: opt, path: abs, source: src, log: opt.Logger.With("sync_root", opt.ID),
		volRel: strings.ToLower(strings.TrimPrefix(abs, filepath.VolumeName(abs))),
		ctx:    cctx, cancel: cancel,
		fetches: map[int64]context.CancelFunc{}, pending: map[string]*time.Timer{}, since: time.Now(),
	}
	if err := s.register(); err != nil {
		cancel()
		return nil, err
	}
	if err := s.connect(); err != nil {
		cancel()
		return nil, err
	}
	s.wg.Add(1)
	go s.watch()
	return s, nil
}

func (s *SyncRoot) register() error {
	path16, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	name16, _ := windows.UTF16PtrFromString(s.opt.ProviderName)
	ver16, _ := windows.UTF16PtrFromString(s.opt.ProviderVersion)
	identity, _ := json.Marshal(map[string]string{"id": s.opt.ID, "source": s.source})
	rootID := []byte("/")
	reg := cfSyncRegistration{
		ProviderName: name16, ProviderVersion: ver16,
		SyncRootIdentity: uintptr(unsafe.Pointer(&identity[0])), SyncRootIdentityLength: uint32(len(identity)),
		FileIdentity: uintptr(unsafe.Pointer(&rootID[0])), FileIdentityLength: uint32(len(rootID)),
		ProviderID: providerID,
	}
	reg.StructSize = uint32(unsafe.Sizeof(reg))
	pol := cfSyncPolicies{
		// 不加 STREAMING_ALLOWED：那会让下载的数据不落盘，失去「打开过就留在本机」的效果。
		HydrationPrimary:  cfHydrationProgressive,
		PopulationPrimary: cfPopulationFull, InSync: cfInSyncTrackAll,
	}
	pol.StructSize = uint32(unsafe.Sizeof(pol))
	r1, _, _ := procCfRegisterSyncRoot.Call(uintptr(unsafe.Pointer(path16)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&pol)), cfRegisterFlagUpdate)
	return hr("注册同步根", r1)
}

func (s *SyncRoot) connect() error {
	initCallbacks()
	s.ctxID = nextCtx.Add(1)
	roots.Store(s.ctxID, s)
	s.table = []cfCallbackRegistration{
		{cfCallbackFetchData, cbFetchData},
		{cfCallbackCancelFetchData, cbCancelFetchData},
		{cfCallbackFetchPlaceholders, cbFetchPlaceholders},
		{cfCallbackNotifyDelete, cbNotifyDelete},
		{cfCallbackNotifyRename, cbNotifyRename},
		{cfCallbackNone, 0},
	}
	path16, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	var key int64
	r1, _, _ := procCfConnectSyncRoot.Call(uintptr(unsafe.Pointer(path16)), uintptr(unsafe.Pointer(&s.table[0])), s.ctxID,
		cfConnectRequireFullPath|cfConnectRequireProcInfo, uintptr(unsafe.Pointer(&key)))
	if err := hr("连接同步根", r1); err != nil {
		roots.Delete(s.ctxID)
		return err
	}
	s.mu.Lock()
	s.connKey = key
	s.connected = true
	s.mu.Unlock()
	return nil
}

// Stop 断开同步根（占位文件保留，下次 Start 继续使用）。
func (s *SyncRoot) Stop() error {
	s.cancel()
	s.mu.Lock()
	if s.dirHandle != 0 {
		windows.CancelIoEx(s.dirHandle, nil)
	}
	for _, t := range s.pending {
		t.Stop()
	}
	key, connected := s.connKey, s.connected
	s.connected = false
	s.mu.Unlock()
	s.wg.Wait()
	roots.Delete(s.ctxID)
	if connected {
		r1, _, _ := procCfDisconnectSyncRoot.Call(uintptr(key))
		return hr("断开同步根", r1)
	}
	return nil
}

// Unregister 断开并注销同步根（目录里的占位文件不再能按需下载；已下载的文件保留）。
func (s *SyncRoot) Unregister() error {
	_ = s.Stop()
	path16, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return err
	}
	r1, _, _ := procCfUnregisterSyncRoot.Call(uintptr(unsafe.Pointer(path16)))
	return hr("注销同步根", r1)
}

// Status 返回状态。
func (s *SyncRoot) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{ID: s.opt.ID, Path: s.path, Source: s.source, Connected: s.connected,
		Hydrations: s.hydrations.Load(), Uploads: s.uploads.Load(), Pending: len(s.pending), LastError: s.lastErr, Since: s.since}
}

func (s *SyncRoot) fail(ev Event) {
	s.mu.Lock()
	s.lastErr = ev.Path + ": " + ev.Error
	s.mu.Unlock()
	s.log.Warn("占位同步出错", "type", ev.Type, "path", ev.Path, "err", ev.Error)
	s.emit(ev)
}

func (s *SyncRoot) emit(ev Event) {
	if s.opt.OnEvent != nil {
		s.opt.OnEvent(ev)
	}
}

// ---- 路径换算 ----

func (s *SyncRoot) unified(rel string) string {
	if rel == "/" {
		return s.source
	}
	if s.source == "/" {
		return rel
	}
	return s.source + rel
}

// relFromNormalized 把回调里的 NormalizedPath（不含盘符的完整路径）换成相对同步根的路径。
func (s *SyncRoot) relFromNormalized(np string) (string, bool) {
	low := strings.ToLower(np)
	if !strings.HasPrefix(low, s.volRel) {
		return "", false
	}
	rest := np[len(s.volRel):]
	if rest != "" && rest[0] != '\\' {
		return "", false
	}
	rel, err := vfs.CleanPath(strings.ReplaceAll(rest, `\`, "/"))
	if err != nil {
		return "", false
	}
	return rel, true
}

func (s *SyncRoot) localPath(rel string) string {
	if rel == "/" {
		return s.path
	}
	return filepath.Join(s.path, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
}

func (s *SyncRoot) relFromLocal(p string) (string, bool) {
	r, err := filepath.Rel(s.path, p)
	if err != nil || strings.HasPrefix(r, "..") {
		return "", false
	}
	if r == "." {
		return "/", true
	}
	rel, err := vfs.CleanPath(filepath.ToSlash(r))
	return rel, err == nil
}

func utf16Str(p *uint16) string {
	if p == nil {
		return ""
	}
	return windows.UTF16PtrToString(p)
}

// windowsNameOK 判断远端文件名能否在 Windows 上表示。
func windowsNameOK(name string) bool {
	if vfs.ValidName(name) != nil || strings.ContainsAny(name, `<>:"|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func filetime(t time.Time) int64 {
	if t.IsZero() {
		t = time.Unix(0, 0)
	}
	ft := windows.NsecToFiletime(t.UnixNano())
	return int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
}

// ---- 回调：按需下载 ----

func (s *SyncRoot) execute(op *cfOperationInfo, params unsafe.Pointer) error {
	op.StructSize = uint32(unsafe.Sizeof(*op))
	r1, _, _ := procCfExecute.Call(uintptr(unsafe.Pointer(op)), uintptr(params))
	return hr("CfExecute", r1)
}

func (s *SyncRoot) onFetchData(info *cfCallbackInfo, p *cfFetchDataParams) {
	// 回调里的指针只在回调期间有效：先把需要的值拷出来，再到后台完成（cfapi 允许异步完成）。
	conn, tkey, rkey := info.ConnectionKey, info.TransferKey, info.RequestKey
	off, length, size := p.RequiredFileOffset, p.RequiredLength, info.FileSize
	np := utf16Str(info.NormalizedPath)
	rel, ok := s.relFromNormalized(np)
	ctx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.fetches[tkey] = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.fetches, tkey)
			s.mu.Unlock()
		}()
		var err error
		if !ok {
			err = fmt.Errorf("路径不在同步根内: %s", np)
		} else {
			err = s.transfer(ctx, conn, tkey, rkey, rel, off, length, size)
		}
		if err != nil {
			s.transferFail(conn, tkey, rkey, off, length)
			s.fail(Event{Type: "hydrate.failed", Path: rel, Error: err.Error()})
			return
		}
		s.hydrations.Add(1)
		s.emit(Event{Type: "hydrate.done", Path: rel})
	}()
}

func (s *SyncRoot) transfer(ctx context.Context, conn, tkey, rkey int64, rel string, off, length, size int64) error {
	if off+length > size {
		length = size - off
	}
	rc, _, err := s.opt.FS.Open(ctx, s.opt.Principal, s.unified(rel), vfs.ReadOptions{Offset: off, Length: length})
	if err != nil {
		return err
	}
	defer rc.Close()
	buf := make([]byte, transferChunk)
	pos := off
	end := off + length
	for pos < end {
		n := int64(len(buf))
		if end-pos < n {
			n = end - pos
		}
		if _, err := io.ReadFull(rc, buf[:n]); err != nil {
			return err
		}
		op := cfOperationInfo{Type: opTransferData, ConnectionKey: conn, TransferKey: tkey, RequestKey: rkey}
		par := cfOpTransferData{Buffer: uintptr(unsafe.Pointer(&buf[0])), Offset: pos, Length: n}
		par.ParamSize = uint32(unsafe.Sizeof(par))
		if err := s.execute(&op, unsafe.Pointer(&par)); err != nil {
			return err
		}
		pos += n
	}
	return nil
}

func (s *SyncRoot) transferFail(conn, tkey, rkey, off, length int64) {
	op := cfOperationInfo{Type: opTransferData, ConnectionKey: conn, TransferKey: tkey, RequestKey: rkey}
	par := cfOpTransferData{CompletionStatus: statusCloudFileUnsuccess, Offset: off, Length: length}
	par.ParamSize = uint32(unsafe.Sizeof(par))
	_ = s.execute(&op, unsafe.Pointer(&par))
}

func (s *SyncRoot) onCancelFetch(info *cfCallbackInfo) {
	s.mu.Lock()
	if c, ok := s.fetches[info.TransferKey]; ok {
		c()
	}
	s.mu.Unlock()
}

// ---- 回调：目录按需填充 ----

func (s *SyncRoot) onFetchPlaceholders(info *cfCallbackInfo, p *cfFetchPlaceholdersParams) {
	conn, tkey, rkey := info.ConnectionKey, info.TransferKey, info.RequestKey
	rel, ok := s.relFromNormalized(utf16Str(info.NormalizedPath))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var err error
		if !ok {
			err = errors.New("路径不在同步根内")
		} else {
			err = s.populate(conn, tkey, rkey, rel)
		}
		if err != nil {
			op := cfOperationInfo{Type: opTransferPlaceholders, ConnectionKey: conn, TransferKey: tkey, RequestKey: rkey}
			par := cfOpTransferPlaceholders{CompletionStatus: statusUnsuccessful}
			par.ParamSize = uint32(unsafe.Sizeof(par))
			_ = s.execute(&op, unsafe.Pointer(&par))
			s.fail(Event{Type: "populate.failed", Path: rel, Error: err.Error()})
		}
	}()
}

func (s *SyncRoot) listRemote(ctx context.Context, rel string) ([]engine.Entry, error) {
	var out []engine.Entry
	cursor := ""
	for {
		res, err := s.opt.FS.List(ctx, s.opt.Principal, s.unified(rel), vfs.ListOptions{Cursor: cursor, Limit: 1000})
		if err != nil {
			return nil, err
		}
		out = append(out, res.Items...)
		if res.NextCursor == "" || res.NextCursor == cursor {
			return out, nil
		}
		cursor = res.NextCursor
	}
}

func (s *SyncRoot) populate(conn, tkey, rkey int64, rel string) error {
	ents, err := s.listRemote(s.ctx, rel)
	if err != nil {
		return err
	}
	infos := make([]cfPlaceholderCreateInfo, 0, len(ents))
	keep := make([][]byte, 0, len(ents)) // 保证 UTF-16 名字与标识在调用期间存活
	names := make([][]uint16, 0, len(ents))
	for _, e := range ents {
		name := e.Name
		if name == "" {
			name = vfs.Base(e.Path)
		}
		if !windowsNameOK(name) {
			s.log.Warn("远端文件名无法在 Windows 上表示，已跳过", "dir", rel, "name", name)
			continue
		}
		n16, err := windows.UTF16FromString(name)
		if err != nil {
			continue
		}
		id := []byte(vfs.Join(rel, name))
		names = append(names, n16)
		keep = append(keep, id)
		attr := uint32(windows.FILE_ATTRIBUTE_NORMAL)
		size := e.Size
		if e.IsDir {
			attr = windows.FILE_ATTRIBUTE_DIRECTORY
			size = 0
		}
		if size < 0 {
			size = 0
		}
		ft := filetime(e.ModTime)
		infos = append(infos, cfPlaceholderCreateInfo{
			RelativeFileName: &names[len(names)-1][0],
			FsMetadata: cfFsMetadata{CreationTime: ft, LastAccessTime: ft, LastWriteTime: ft, ChangeTime: ft,
				FileAttributes: attr, FileSize: size},
			FileIdentity: uintptr(unsafe.Pointer(&keep[len(keep)-1][0])), FileIdentityLength: uint32(len(id)),
			Flags: cfPlaceholderMarkInSync,
		})
	}
	op := cfOperationInfo{Type: opTransferPlaceholders, ConnectionKey: conn, TransferKey: tkey, RequestKey: rkey}
	par := cfOpTransferPlaceholders{PlaceholderTotalCount: int64(len(infos)), PlaceholderCount: uint32(len(infos))}
	if len(infos) > 0 {
		par.PlaceholderArray = &infos[0]
	}
	par.ParamSize = uint32(unsafe.Sizeof(par))
	return s.execute(&op, unsafe.Pointer(&par))
}

// ---- 回调：删除与改名 ----

func (s *SyncRoot) ack(opType uint32, conn, tkey, rkey int64, status int32) {
	op := cfOperationInfo{Type: opType, ConnectionKey: conn, TransferKey: tkey, RequestKey: rkey}
	par := cfOpAck{CompletionStatus: status}
	par.ParamSize = uint32(unsafe.Sizeof(par))
	_ = s.execute(&op, unsafe.Pointer(&par))
}

func (s *SyncRoot) onNotifyDelete(info *cfCallbackInfo, p *cfDeleteParams) {
	conn, tkey, rkey := info.ConnectionKey, info.TransferKey, info.RequestKey
	rel, ok := s.relFromNormalized(utf16Str(info.NormalizedPath))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		status := int32(0)
		if ok && rel != "/" {
			err := s.opt.FS.Delete(s.ctx, s.opt.Principal, s.unified(rel), false)
			if err != nil && !errors.Is(err, vfs.ErrNotExist) {
				status = statusUnsuccessful
				s.fail(Event{Type: "delete.failed", Path: rel, Error: err.Error()})
			}
		}
		s.ack(opAckDelete, conn, tkey, rkey, status)
	}()
}

func (s *SyncRoot) onNotifyRename(info *cfCallbackInfo, p *cfRenameParams) {
	conn, tkey, rkey := info.ConnectionKey, info.TransferKey, info.RequestKey
	flags := p.Flags
	src, sok := s.relFromNormalized(utf16Str(info.NormalizedPath))
	dst, dok := s.relFromNormalized(utf16Str(p.TargetPath))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		status := int32(0)
		var err error
		switch {
		case sok && dok && flags&cfRenameSourceInScope != 0 && flags&cfRenameTargetInScope != 0:
			_, _, err = s.opt.FS.Move(s.ctx, s.opt.Principal, s.unified(src), s.unified(dst), engine.ConflictError)
		case sok && flags&cfRenameTargetInScope == 0:
			// 移出同步根：远端删除（进回收站）。
			err = s.opt.FS.Delete(s.ctx, s.opt.Principal, s.unified(src), false)
		}
		if err != nil {
			status = statusUnsuccessful
			s.fail(Event{Type: "rename.failed", Path: src, Error: err.Error()})
		}
		s.ack(opAckRename, conn, tkey, rkey, status)
	}()
}

// ---- 本地修改上传 ----

// watch 监视同步根目录，发现新建 / 修改的文件后延迟上传。
func (s *SyncRoot) watch() {
	defer s.wg.Done()
	p16, err := windows.UTF16PtrFromString(s.path)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(p16, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		s.fail(Event{Type: "watch.failed", Path: "/", Error: err.Error()})
		return
	}
	s.mu.Lock()
	s.dirHandle = h
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.dirHandle = 0
		s.mu.Unlock()
		windows.CloseHandle(h)
	}()
	// 启动时扫描一次，处理离线期间的修改。
	s.scan()
	buf := make([]byte, 64<<10)
	// 属性变化：资源管理器自带的「始终保留在此设备上 / 释放空间」只改文件的 PINNED / UNPINNED 属性，由 checkPinAttr 处理
	mask := uint32(windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES)
	for s.ctx.Err() == nil {
		var n uint32
		if err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, mask, &n, nil, 0); err != nil {
			if s.ctx.Err() != nil {
				return
			}
			s.log.Warn("监视同步根失败，稍后重试", "err", err)
			time.Sleep(5 * time.Second)
			continue
		}
		if n == 0 {
			s.scan() // 缓冲区溢出：全量扫描
			continue
		}
		var off uint32
		for {
			if off+12 > n {
				break
			}
			next := *(*uint32)(unsafe.Pointer(&buf[off]))
			action := *(*uint32)(unsafe.Pointer(&buf[off+4]))
			nameLen := *(*uint32)(unsafe.Pointer(&buf[off+8]))
			if off+12+nameLen > n {
				break
			}
			name16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[off+12])), nameLen/2)
			name := windows.UTF16ToString(name16)
			if action == windows.FILE_ACTION_ADDED || action == windows.FILE_ACTION_MODIFIED || action == windows.FILE_ACTION_RENAMED_NEW_NAME {
				if rel, ok := s.relFromLocal(filepath.Join(s.path, name)); ok {
					s.schedule(rel)
				}
				if action == windows.FILE_ACTION_MODIFIED {
					s.checkPinAttr(filepath.Join(s.path, name))
				}
			}
			if next == 0 {
				break
			}
			off += next
		}
	}
}

func (s *SyncRoot) scan() {
	_ = filepath.WalkDir(s.path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || s.ctx.Err() != nil {
			return nil
		}
		if rel, ok := s.relFromLocal(p); ok && rel != "/" {
			s.schedule(rel)
		}
		return nil
	})
}

func (s *SyncRoot) schedule(rel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	if t, ok := s.pending[rel]; ok {
		t.Reset(s.opt.UploadDelay)
		return
	}
	s.pending[rel] = time.AfterFunc(s.opt.UploadDelay, func() {
		s.mu.Lock()
		delete(s.pending, rel)
		s.mu.Unlock()
		if s.ctx.Err() != nil {
			return
		}
		if err := s.syncLocal(rel); err != nil {
			s.fail(Event{Type: "upload.failed", Path: rel, Error: err.Error()})
			s.mu.Lock()
			if s.ctx.Err() == nil {
				// 失败后 30 秒再试（文件可能仍被别的程序独占）。
				s.pending[rel] = time.AfterFunc(30*time.Second, func() { s.schedule(rel) })
			}
			s.mu.Unlock()
		}
	})
}

func openForAttrs(p string, dir bool) (windows.Handle, error) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, err
	}
	flags := uint32(0)
	if dir {
		flags = windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	return windows.CreateFile(p16, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES|windows.FILE_WRITE_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, flags, 0)
}

// placeholderState 返回 (是否占位, 是否已同步)。
func placeholderState(h windows.Handle) (bool, bool) {
	var info cfPlaceholderBasicInfo
	var ret uint32
	r1, _, _ := procCfGetPlaceholderInfo.Call(uintptr(h), cfPlaceholderInfoBasic, uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info), uintptr(unsafe.Pointer(&ret)))
	if int32(r1) < 0 {
		return false, false
	}
	return true, info.InSyncState == cfInSyncStateInSync
}

// syncLocal 把本地新建 / 修改的条目同步到远端，并标记为已同步的占位。
func (s *SyncRoot) syncLocal(rel string) error {
	lp := s.localPath(rel)
	fi, err := os.Lstat(lp)
	if err != nil {
		return nil // 已删除或改名，由回调处理
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	h, err := openForAttrs(lp, fi.IsDir())
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	isPH, inSync := placeholderState(h)
	if isPH && inSync {
		return nil
	}
	if fi.IsDir() {
		if _, err := s.opt.FS.Mkdir(s.ctx, s.opt.Principal, s.unified(rel)); err != nil && !errors.Is(err, vfs.ErrExist) {
			return err
		}
	} else {
		var attrs uint32
		if a, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(lp)); err == nil {
			attrs = a
		}
		if attrs&fileAttrRecallOnDataAcces != 0 {
			return nil // 未下载的占位，没有本地修改
		}
		f, err := os.Open(lp)
		if err != nil {
			return err
		}
		_, err = s.opt.FS.Write(s.ctx, s.opt.Principal, s.unified(rel), f, engine.WriteOptions{
			Size: fi.Size(), Conflict: engine.ConflictOverwrite, ModTime: fi.ModTime(),
		})
		f.Close()
		if err != nil {
			return err
		}
		s.uploads.Add(1)
	}
	if isPH {
		r1, _, _ := procCfSetInSyncState.Call(uintptr(h), cfInSyncStateInSync, 0, 0)
		if err := hr("标记已同步", r1); err != nil {
			return err
		}
	} else {
		id := []byte(rel)
		r1, _, _ := procCfConvertToPlaceholder.Call(uintptr(h), uintptr(unsafe.Pointer(&id[0])), uintptr(len(id)), cfConvertMarkInSync, 0, 0)
		if err := hr("转换为占位", r1); err != nil {
			return err
		}
	}
	s.emit(Event{Type: "upload.done", Path: rel})
	return nil
}

// ---- 固定与释放空间 ----

// Pin 设置「始终保留在此设备上」（pin=true，并在后台下载全部内容）或取消。
func (s *SyncRoot) Pin(rel string, pin bool) error {
	rel, err := vfs.CleanPath(rel)
	if err != nil {
		return err
	}
	lp := s.localPath(rel)
	fi, err := os.Stat(lp)
	if err != nil {
		return err
	}
	h, err := openForAttrs(lp, fi.IsDir())
	if err != nil {
		return err
	}
	state := uintptr(cfPinUnpinned)
	if pin {
		state = cfPinPinned
	}
	flags := uintptr(0)
	if fi.IsDir() {
		flags = cfSetPinRecurse
	}
	r1, _, _ := procCfSetPinState.Call(uintptr(h), state, flags, 0)
	windows.CloseHandle(h)
	if err := hr("设置固定状态", r1); err != nil {
		return err
	}
	if pin {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.walkFiles(lp, func(p string) {
				fh, err := openForAttrs(p, false)
				if err != nil {
					return
				}
				// Length = -1 表示到文件末尾。
				r1, _, _ := procCfHydratePlaceholder.Call(uintptr(fh), 0, ^uintptr(0), 0, 0)
				windows.CloseHandle(fh)
				if err := hr("下载占位文件", r1); err != nil {
					r, _ := s.relFromLocal(p)
					s.fail(Event{Type: "hydrate.failed", Path: r, Error: err.Error()})
				}
			})
		}()
	}
	return nil
}

// Free 释放空间：取消固定并把已下载的文件变回占位（未同步的修改不释放）。
func (s *SyncRoot) Free(rel string) error {
	rel, err := vfs.CleanPath(rel)
	if err != nil {
		return err
	}
	if err := s.Pin(rel, false); err != nil {
		return err
	}
	var first error
	s.walkFiles(s.localPath(rel), func(p string) {
		fh, err := openForAttrs(p, false)
		if err != nil {
			return
		}
		defer windows.CloseHandle(fh)
		if isPH, inSync := placeholderState(fh); !isPH || !inSync {
			return
		}
		r1, _, _ := procCfDehydratePlaceholder.Call(uintptr(fh), 0, ^uintptr(0), 0, 0)
		if err := hr("释放空间", r1); err != nil && first == nil {
			first = err
		}
	})
	return first
}

func (s *SyncRoot) walkFiles(root string, fn func(p string)) {
	fi, err := os.Stat(root)
	if err != nil {
		return
	}
	if !fi.IsDir() {
		fn(root)
		return
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || s.ctx.Err() != nil {
			return nil
		}
		if !d.IsDir() {
			fn(p)
		}
		return nil
	})
}

// ---- 资源管理器自带的固定 / 释放空间 ----

const (
	fileAttrPinned   = 0x00080000 // FILE_ATTRIBUTE_PINNED
	fileAttrUnpinned = 0x00100000 // FILE_ATTRIBUTE_UNPINNED
)

// checkPinAttr 按文件的固定属性补做下载或释放：资源管理器（Windows 10 1709 起）对同步根里的文件提供「始终保留在此设备上」
// 「释放空间」，它们只设置 PINNED / UNPINNED 属性，下载与释放由同步提供者完成。目录的属性由系统传给子项，这里只处理文件。
func (s *SyncRoot) checkPinAttr(lp string) {
	p16, err := windows.UTF16PtrFromString(lp)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p16)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return
	}
	recall := attrs&fileAttrRecallOnDataAcces != 0
	var hydrate bool
	switch {
	case attrs&fileAttrPinned != 0 && recall:
		hydrate = true
	case attrs&fileAttrUnpinned != 0 && !recall:
		hydrate = false
	default:
		return
	}
	if _, busy := s.pinBusy.LoadOrStore(strings.ToLower(lp), true); busy {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.pinBusy.Delete(strings.ToLower(lp))
		if s.ctx.Err() != nil {
			return
		}
		fh, err := openForAttrs(lp, false)
		if err != nil {
			return
		}
		defer windows.CloseHandle(fh)
		rel, _ := s.relFromLocal(lp)
		if hydrate {
			r1, _, _ := procCfHydratePlaceholder.Call(uintptr(fh), 0, ^uintptr(0), 0, 0)
			if err := hr("下载占位文件", r1); err != nil {
				s.fail(Event{Type: "hydrate.failed", Path: rel, Error: err.Error()})
			}
			return
		}
		if isPH, inSync := placeholderState(fh); !isPH || !inSync {
			return // 还没上传的修改不释放
		}
		r1, _, _ := procCfDehydratePlaceholder.Call(uintptr(fh), 0, ^uintptr(0), 0, 0)
		if err := hr("释放空间", r1); err != nil {
			s.fail(Event{Type: "dehydrate.failed", Path: rel, Error: err.Error()})
		}
	}()
}
