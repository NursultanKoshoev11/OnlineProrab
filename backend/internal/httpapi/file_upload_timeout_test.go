package httpapi

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slowBody hands out the request body in small pieces with a pause between
// them, the way a phone on a weak mobile connection does.
type slowBody struct {
	data   []byte
	offset int
	pause  time.Duration
	chunk  int
}

func (s *slowBody) Read(p []byte) (int, error) {
	if s.offset >= len(s.data) {
		return 0, io.EOF
	}
	time.Sleep(s.pause)
	size := s.chunk
	if size > len(p) {
		size = len(p)
	}
	if s.offset+size > len(s.data) {
		size = len(s.data) - s.offset
	}
	copy(p, s.data[s.offset:s.offset+size])
	s.offset += size
	return size, nil
}

func multipartUpload(t *testing.T, fileBytes []byte) (contentType string, body []byte) {
	t.Helper()
	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)
	if err := writer.WriteField("project_id", "11111111-1111-1111-1111-111111111111"); err != nil {
		t.Fatalf("write field: %v", err)
	}
	part, err := writer.CreateFormFile("file", "photo.jpg")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(fileBytes); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	return writer.FormDataContentType(), buffer.Bytes()
}

// A photo sent slowly must still arrive. The server-wide ReadTimeout covers
// reading the whole request, so before uploads got their own deadline a 3 MB
// photo at 150 KiB/s — twenty-one seconds, an ordinary weak signal — was cut
// off at fifteen and the user was told the file was too large.
func TestUploadSurvivesAClientSlowerThanTheServerReadTimeout(t *testing.T) {
	var parsed bool
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !readUploadBody(w, r, 10*1024*1024) {
			return
		}
		parsed = r.MultipartForm != nil && len(r.MultipartForm.File["file"]) == 1
		w.WriteHeader(http.StatusOK)
	}))
	// Far shorter than the client takes, so the test fails in milliseconds
	// rather than seconds if the per-request deadline is ever removed.
	server.Config.ReadTimeout = 300 * time.Millisecond
	server.Start()
	defer server.Close()

	contentType, body := multipartUpload(t, bytes.Repeat([]byte{0x42}, 64*1024))
	request, err := http.NewRequest(http.MethodPost, server.URL, &slowBody{
		data:  body,
		pause: 60 * time.Millisecond,
		chunk: 8 * 1024,
	})
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", contentType)
	request.ContentLength = int64(len(body))

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("slow upload failed to complete: %v", err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(response.Body, 1<<16))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("slow upload rejected: %d %s", response.StatusCode, strings.TrimSpace(string(payload)))
	}
	if !parsed {
		t.Fatal("the handler did not receive the file")
	}
}

// A file over the limit has to say so, and say it in the words the app shows.
// The old message blamed the file for both cases, which sent people looking for
// a smaller photo when their connection had simply dropped.
func TestUploadTooLargeIsReportedAsTooLarge(t *testing.T) {
	recorder := httptest.NewRecorder()
	contentType, body := multipartUpload(t, bytes.Repeat([]byte{0x42}, 3*1024*1024))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files/upload", bytes.NewReader(body))
	request.Header.Set("Content-Type", contentType)

	if readUploadBody(recorder, request, 1024*1024) {
		t.Fatal("a file over the limit was accepted")
	}
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "1 МБ") {
		t.Fatalf("the message does not name the limit: %s", recorder.Body.String())
	}
}

// Only a body that is genuinely unreadable gets the generic answer.
func TestUploadRejectsAMalformedBody(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/files/upload", strings.NewReader("not multipart at all"))
	request.Header.Set("Content-Type", "multipart/form-data; boundary=nothing-like-this")

	if readUploadBody(recorder, request, 10*1024*1024) {
		t.Fatal("a malformed body was accepted")
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
	}
}
