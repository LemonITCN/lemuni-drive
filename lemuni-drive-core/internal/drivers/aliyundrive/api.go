package aliyundrive

import (
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 接口路径：网页端与开放平台字段基本一致，路径不同。
type apiOp int

const (
	opList apiOp = iota
	opGet
	opGetByPath
	opDownloadURL
	opCreate
	opUploadURL
	opComplete
	opUpdate
	opTrash
	opRestore
	opDelete
	opMove
	opCopy
	opSearch
	opUser
	opQuota
	opShareCreate
	opShareList
	opShareCancel
	opVideoPlay
)

var webPaths = map[apiOp]string{
	opList:        "/adrive/v3/file/list",
	opGet:         "/v2/file/get",
	opDownloadURL: "/v2/file/get_download_url",
	opCreate:      "/adrive/v2/file/createWithFolders",
	opUploadURL:   "/v2/file/get_upload_url",
	opComplete:    "/v2/file/complete",
	opUpdate:      "/v3/file/update",
	opTrash:       "/v2/recyclebin/trash",
	opRestore:     "/v2/recyclebin/restore",
	opDelete:      "/v3/batch", // 子请求 /file/delete
	opMove:        "/v3/batch", // 子请求 /file/move
	opCopy:        "/v3/batch", // 子请求 /file/copy
	opSearch:      "/adrive/v3/file/search",
	opUser:        "/v2/user/get",
	opQuota:       "/adrive/v1/user/driveCapacityDetails",
	opShareCreate: "/adrive/v2/share_link/create",
	opShareList:   "/adrive/v3/share_link/list",
	opShareCancel: "/adrive/v2/share_link/cancel",
	opVideoPlay:   "/v2/file/get_video_preview_play_info",
}

var openPaths = map[apiOp]string{
	opList:        "/adrive/v1.0/openFile/list",
	opGet:         "/adrive/v1.0/openFile/get",
	opGetByPath:   "/adrive/v1.0/openFile/get_by_path",
	opDownloadURL: "/adrive/v1.0/openFile/getDownloadUrl",
	opCreate:      "/adrive/v1.0/openFile/create",
	opUploadURL:   "/adrive/v1.0/openFile/getUploadUrl",
	opComplete:    "/adrive/v1.0/openFile/complete",
	opUpdate:      "/adrive/v1.0/openFile/update",
	opTrash:       "/adrive/v1.0/openFile/recyclebin/trash",
	opDelete:      "/adrive/v1.0/openFile/delete",
	opMove:        "/adrive/v1.0/openFile/move",
	opCopy:        "/adrive/v1.0/openFile/copy",
	opSearch:      "/adrive/v1.0/openFile/search",
	opUser:        "/adrive/v1.0/user/getDriveInfo",
	opQuota:       "/adrive/v1.0/user/getSpaceInfo",
	opVideoPlay:   "/adrive/v1.0/openFile/getVideoPreviewPlayInfo",
}

// path 返回接口路径；不支持时返回空。
func (s *storage) path(op apiOp) string {
	if s.isWeb() {
		return webPaths[op]
	}
	return openPaths[op]
}

// afile 是接口返回的文件信息（两套接口字段一致）。
type afile struct {
	DriveID         string `json:"drive_id"`
	FileID          string `json:"file_id"`
	ParentFileID    string `json:"parent_file_id"`
	Name            string `json:"name"`
	Type            string `json:"type"` // file / folder
	Size            int64  `json:"size"`
	ContentHash     string `json:"content_hash"`
	ContentHashName string `json:"content_hash_name"`
	MimeType        string `json:"mime_type"`
	Category        string `json:"category"`
	Thumbnail       string `json:"thumbnail"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	// 上传相关
	UploadID     string     `json:"upload_id,omitempty"`
	RapidUpload  bool       `json:"rapid_upload,omitempty"`
	Exist        bool       `json:"exist,omitempty"`
	PartInfoList []partInfo `json:"part_info_list,omitempty"`
}

type partInfo struct {
	PartNumber int    `json:"part_number"`
	UploadURL  string `json:"upload_url,omitempty"`
}

func (f afile) isDir() bool { return f.Type == "folder" }

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// toEntry 把接口文件信息转换成 vfs.Entry。
func toEntry(p string, f afile) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: f.isDir(), ID: f.FileID, ModTime: parseTime(f.UpdatedAt)}
	if p == "/" {
		e.Name = ""
	}
	if !e.IsDir {
		e.Size = f.Size
		e.MIME = f.MimeType
		if f.ContentHash != "" && (f.ContentHashName == "" || strings.EqualFold(f.ContentHashName, "sha1")) {
			e.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(f.ContentHash)}
		}
	}
	if f.Category != "" {
		e.Extra = map[string]any{"category": f.Category}
	}
	return e
}
