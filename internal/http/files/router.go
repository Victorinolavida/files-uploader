package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"files-uploader/internal/dto"
	"files-uploader/internal/events"
	"files-uploader/internal/http/middleware"
	"files-uploader/internal/models"
	filesrepository "files-uploader/internal/repository/files"
	"files-uploader/internal/service"
	"files-uploader/pkg/http/response"

	"github.com/google/uuid"
)

type Router struct {
	render   func(http.ResponseWriter, any)
	serv     service.FileService
	hub      *events.Hub
	csrfName string
}

var AllowedContentTypes = []string{
	"image/jpeg",
	"image/png",
	"image/gif",
	"image/webp",
	"image/svg+xml",
	"application/pdf",
	"application/json",
	"text/csv",
	"text/plain",
	"text/html",
	"text/css",
	"text/javascript",
	"application/x-apple-diskimage",
	"application/xml",
	"application/zip",
	"audio/mpeg",
	"audio/wav",
	"video/mp4",
	"video/webm",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

func NewRouter(render func(http.ResponseWriter, any), serv service.FileService, hub *events.Hub, csrfName string, protect, pageAuth func(http.Handler) http.Handler) http.Handler {
	r := &Router{render, serv, hub, csrfName}

	mux := http.NewServeMux()
	mux.HandleFunc("/", notFound)
	mux.Handle("GET /home", pageAuth(http.HandlerFunc(r.Home)))
	mux.Handle("POST /uploads", protect(http.HandlerFunc(r.Uploads)))
	mux.Handle("POST /uploads/{id}/parts", protect(http.HandlerFunc(r.UploadParts)))
	mux.Handle("POST /uploads/{id}/complete", protect(http.HandlerFunc(r.FileComplete)))
	mux.Handle("GET /uploads/list", protect(http.HandlerFunc(r.ListUploads)))
	mux.Handle("GET /uploads/events", protect(http.HandlerFunc(r.UploadEvents)))
	mux.Handle("DELETE /uploads/{id}", protect(http.HandlerFunc(r.DeleteUpload)))
	return mux
}

func notFound(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		http.Redirect(w, r, "/home", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	response.SendError(w, "not found", http.StatusNotFound)
}

func (r *Router) Home(w http.ResponseWriter, _ *http.Request) {
	data := map[string]any{
		"Year":           time.Now().Year(),
		"CSRFCookieName": r.csrfName,
	}
	r.render(w, data)
}

type FileMetadata struct {
	FileName    string `json:"file_name"`
	ContentType string `json:"content_type"`
	SizeBites   int    `json:"size_bytes"`
}

func (r *Router) Uploads(w http.ResponseWriter, re *http.Request) {
	userID, ok := middleware.UserID(re.Context())
	if !ok {
		response.SendError(w, "unauthenticated", http.StatusUnauthorized)
		return
	}

	fileMetadata, err := response.ReadFromBody[FileMetadata](re)
	if err != nil {
		if errors.Is(err, response.ErrEmtpyBody) {
			response.SendError(w, err.Error(), http.StatusBadRequest)
			return
		}
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if fileMetadata.FileName == "" {
		slog.Warn("file name is empty")
		response.SendError(w, "file name is empty", http.StatusBadRequest)
		return
	}

	if fileMetadata.SizeBites <= 0 || fileMetadata.SizeBites > models.MaxSize {
		slog.Warn("file size is invalid")
		response.SendError(w, "file size is invalid, have size 0 or pass 4GB", http.StatusBadRequest)
		return
	}

	if !slices.Contains(AllowedContentTypes, fileMetadata.ContentType) {
		msg := fmt.Sprintf("invalid content_type: %s", fileMetadata.ContentType)
		slog.Warn("content_type not allowed", slog.Any("error", msg))
		response.SendError(w, msg, http.StatusBadRequest)
		return
	}

	file, err := models.NewFile(
		userID,
		fileMetadata.FileName,
		fileMetadata.ContentType,
		fileMetadata.SizeBites,
	)
	if err != nil {
		slog.Error("invalid data", slog.Any("error", err))
		response.SendError(w, err.Error(), http.StatusBadRequest)
		return
	}

	err = r.serv.SaveFileMetadata(re.Context(), file)
	if err != nil {
		slog.Error("saving file", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	slog.Info("success save metadata")

	slog.Info("handle presign file", slog.String("mode", file.Mode))
	if file.Mode == string(models.SinglePart) {
		out, ttl, err := r.serv.PresignSingle(re.Context(), file.ObjectKey, file.ContentType, file.SizeBites)
		if err != nil {
			slog.Error("presign file", slog.Any("error", err))
			response.SendError(w, "internal server error", http.StatusInternalServerError)
			return
		}

		resp := dto.FileSingleUploadResponse{
			CommonFileResponse: dto.CommonFileResponse{
				UploadID:  file.ID.String(),
				ExpiresAt: ttl.String(),
				Mode:      file.Mode,
			},
			Method: out.Method,
			URL:    out.URL,
			Headers: map[string]any{
				"Content-Type": file.ContentType,
			},
		}
		resBytes, err := json.Marshal(resp)
		if err != nil {
			slog.Error("marshaling file", slog.Any("error", err))
			response.SendError(w, "internal server error", http.StatusInternalServerError)
			return
		}
		w.Write(resBytes)
		return
	}

	out, ttl, err := r.serv.PresignMultipart(
		re.Context(), file,
	)
	if err != nil {
		slog.Error("presigning multipart file", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	resp := dto.FileMultipleUploadResponse{
		CommonFileResponse: dto.CommonFileResponse{
			ExpiresAt: ttl.String(),
			Mode:      file.Mode,
			UploadID:  *file.MultipartUploadID,
		},
		PartCount: file.PartCount,
		PartSize:  file.PartSize,
		Parts: []dto.FileMultipleUploadPart{
			{
				PartNumber: 1,
				Method:     out.Method,
				URL:        out.URL,
				Headers: map[string]any{
					"Content-Type": file.ContentType,
				},
			},
		},
	}
	resBytes, err := json.Marshal(resp)
	if err != nil {
		slog.Error("marshaling file", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Write(resBytes)
}

func (r *Router) UploadParts(w http.ResponseWriter, re *http.Request) {
	uploadID := re.PathValue("id")
	if uploadID == "" {
		response.SendError(w, "upload_id must be not empty", http.StatusBadRequest)
		return
	}

	body := new(dto.FilePartsRequest)
	decoder := json.NewDecoder(re.Body)
	err := decoder.Decode(body)
	defer re.Body.Close()
	if err != nil {
		if err == io.EOF {
			response.SendError(w, "body empty", http.StatusBadRequest)
			return
		}
		slog.Error("error decoding body", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if len(body.PartNumbers) == 0 {
		response.SendError(w, "part_numbers is empty", http.StatusBadRequest)
		return
	}
	if len(body.PartNumbers) > 10 {
		response.SendError(w, "part_numbers is too big", http.StatusBadRequest)
		return
	}
	seen := make(map[int]bool, len(body.PartNumbers))
	for _, n := range body.PartNumbers {
		if n < 1 || seen[n] {
			response.SendError(w, "invalid part number", http.StatusBadRequest)
			return
		}
		seen[n] = true
	}

	file, err := r.serv.FindFileByMultipartID(re.Context(), uploadID)
	if err != nil {
		response.SendError(w, "file not found", http.StatusBadRequest)
		return
	}
	userID, ok := middleware.UserID(re.Context())
	if !ok || file.UserID != userID {
		response.SendError(w, "file not found", http.StatusNotFound)
		return
	}
	if file.Mode != string(models.MultiPart) || file.MultipartUploadID == nil || file.PartCount == 0 {
		slog.Error("file is an invalid to use this endpoint", slog.Any("id", file.ID.String()))
		response.SendError(w, "file not found", http.StatusConflict)
		return
	}

	if file.Status != string(models.PendingStatus) {
		slog.Error("file is an invalid status",
			slog.Any("id", file.ID.String()),
			slog.Any("status", file.Status),
		)
		response.SendError(w, "file is already processed", http.StatusConflict)
		return
	}
	for _, n := range body.PartNumbers {
		if n > file.PartCount {
			slog.Error("invalid part number, args is bigger thatn part_count")
			response.SendError(w, "invalid part number", http.StatusBadRequest)
			return
		}
	}

	output, ttl, err := r.serv.PresignPartRange(re.Context(), file.ObjectKey, *file.MultipartUploadID, body.PartNumbers)
	if err != nil {
		slog.Error("error presigned parts", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	resp := dto.FilePartsResponse{
		ExpiresAt: ttl.String(),
	}
	parts := make([]dto.FilePartResponse, len(output))
	for idx, o := range output {
		parts[idx] = dto.FilePartResponse{
			PartNumber: body.PartNumbers[idx],
			URL:        o.URL,
		}
	}
	resp.Parts = parts
	responseBytes, err := json.Marshal(resp)
	if err != nil {
		slog.Error("marshaling reponsee ", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write(responseBytes)
}

func (r *Router) FileComplete(w http.ResponseWriter, re *http.Request) {
	uploadID := re.PathValue("id")
	if uploadID == "" {
		response.SendError(w, "upload_id must be not empty", http.StatusBadRequest)
		return
	}
	file, err := r.serv.FindFileByMultipartID(re.Context(), uploadID)
	if err != nil {
		response.SendError(w, "file not found", http.StatusBadRequest)
		return
	}
	userID, ok := middleware.UserID(re.Context())
	if !ok || file.UserID != userID {
		response.SendError(w, "file not found", http.StatusNotFound)
		return
	}

	if file.Mode != string(models.MultiPart) || file.MultipartUploadID == nil || file.PartCount == 0 {
		slog.Error("file is an invalid to use this endpoint", slog.Any("id", file.ID.String()))
		response.SendError(w, "file not found", http.StatusConflict)
		return
	}

	parts, err := r.serv.ListAllParts(re.Context(), file.ObjectKey, *file.MultipartUploadID)
	if err != nil {
		slog.Error("can not list parts", slog.Any("id", file.ID.String()))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if len(parts.Parts) != file.PartCount {
		response.SendError(w, "number of parts not match", http.StatusConflict)
		return
	}
	size := 0
	partNumbers := make([]int, 0)
	for _, part := range parts.Parts {
		size += int(*part.Size)
		partNumbers = append(partNumbers, int(*part.PartNumber))
	}
	if !isConsecutive(partNumbers) {
		response.SendError(w, "some part is missing", http.StatusConflict)
		return
	}
	if size != file.SizeBites {
		response.SendError(w, "file size and sum part file size does not match", http.StatusConflict)
		return
	}

	err = r.serv.CompleteFileUpload(re.Context(), file, parts)
	if err != nil {
		slog.Error("can not complete file upload", slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	res := dto.FileCompletedResponse{
		UploadID: *file.MultipartUploadID,
		Status:   "completing",
	}

	resBytes, _ := json.Marshal(res)

	w.WriteHeader(http.StatusOK)
	w.Write(resBytes)
}

func (r *Router) ListUploads(w http.ResponseWriter, re *http.Request) {
	userID, ok := middleware.UserID(re.Context())
	if !ok {
		response.SendError(w, "unauthenticated", http.StatusUnauthorized)
		return
	}

	files, err := r.serv.ListFiles(re.Context(), userID)
	if err != nil {
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	resp := make([]dto.FileListItem, 0, len(files))
	for _, f := range files {
		item, err := r.fileListItem(re.Context(), f)
		if err != nil {
			slog.Error("presign download", slog.Any("error", err))
			continue
		}
		resp = append(resp, item)
	}

	w.Header().Set("Content-Type", "application/json")
	resBytes, _ := json.Marshal(resp)
	w.WriteHeader(http.StatusOK)
	w.Write(resBytes)
}

func (r *Router) DeleteUpload(w http.ResponseWriter, re *http.Request) {
	userID, ok := middleware.UserID(re.Context())
	if !ok {
		response.SendError(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(re.PathValue("id"))
	if err != nil {
		response.SendError(w, "file not found", http.StatusNotFound)
		return
	}

	if err := r.serv.DeleteFile(re.Context(), userID, id); err != nil {
		if errors.Is(err, filesrepository.ErrFileNotFound) {
			response.SendError(w, "file not found", http.StatusNotFound)
			return
		}
		slog.Error("error deleting file", slog.Any("id", id), slog.Any("error", err))
		response.SendError(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *Router) UploadEvents(w http.ResponseWriter, re *http.Request) {
	userID, ok := middleware.UserID(re.Context())
	if !ok {
		response.SendError(w, "unauthenticated", http.StatusUnauthorized)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		response.SendError(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ctx := re.Context()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	var updates <-chan events.UploadedEvent
	unsubscribe := func() {}
	if r.hub != nil {
		updates, unsubscribe = r.hub.Subscribe(userID.String())
	}
	defer unsubscribe()

	seen := make(map[string]struct{})
	snapshot := make([]dto.FileListItem, 0)
	files, err := r.serv.ListFiles(ctx, userID)
	if err != nil {
		slog.Error("list files for events", slog.Any("error", err))
	} else {
		snapshot = make([]dto.FileListItem, 0, len(files))
		for _, f := range files {
			item, err := r.fileListItem(ctx, f)
			if err != nil {
				slog.Error("presign download for events", slog.Any("error", err))
				continue
			}
			snapshot = append(snapshot, item)
			seen[f.ID.String()] = struct{}{}
		}
	}

	if data, err := json.Marshal(snapshot); err == nil {
		fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", data)
	}
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-updates:
			if _, ok := seen[ev.FileID]; ok {
				continue
			}
			seen[ev.FileID] = struct{}{}

			presign, _, err := r.serv.PresignDownload(ctx, ev.ObjectKey, ev.Name, ev.ContentType)
			if err != nil {
				slog.Error("presign download for event", slog.Any("error", err))
				continue
			}

			item := dto.FileListItem{
				ID:          ev.FileID,
				Name:        ev.Name,
				Size:        ev.Size,
				ContentType: ev.ContentType,
				CreatedAt:   ev.CreatedAt,
				DownloadURL: presign.URL,
			}
			data, err := json.Marshal(item)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: file\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

func (r *Router) fileListItem(ctx context.Context, f *models.File) (dto.FileListItem, error) {
	presign, _, err := r.serv.PresignDownload(ctx, f.ObjectKey, f.FileName, f.ContentType)
	if err != nil {
		return dto.FileListItem{}, err
	}
	return dto.FileListItem{
		ID:          f.ID.String(),
		Name:        f.FileName,
		Size:        f.SizeBites,
		ContentType: f.ContentType,
		CreatedAt:   f.CreatedAt,
		DownloadURL: presign.URL,
	}, nil
}

func isConsecutive(nums []int) bool {
	if len(nums) <= 1 {
		return true
	}
	seen := make(map[int]bool)
	minNum := nums[0]
	maxNum := nums[0]

	for _, num := range nums {
		if seen[num] { // duplicated
			return false
		}
		seen[num] = true
		if num < minNum {
			minNum = num
		}
		if num > maxNum {
			maxNum = num
		}

	}
	return maxNum-minNum == len(nums)-1
}
