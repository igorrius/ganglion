package telegramtest

import (
	"encoding/json"
	"net/http"
	"strings"
)

// filePrefix is where the fake keeps files: the file_path getFile gives is
// filePrefix + file_id.
const filePrefix = "files/"

// storedFile is a file a test or a lab peer registered.
type storedFile struct {
	data     []byte
	reported int64 // file_size getFile says; negative: it says none
}

// AddFile registers the bytes the bot gets for file_id, from getFile and
// the file route (GET /file/bot<token>/<file_path>). getFile reports the
// true size.
func (s *Server) AddFile(fileID string, data []byte) {
	s.AddFileReporting(fileID, data, int64(len(data)))
}

// AddFileReporting is AddFile for a server that says another size than
// the file's: getFile reports reported bytes (none when it is negative),
// and the file route sends data whatever it said.
func (s *Server) AddFileReporting(fileID string, data []byte, reported int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[fileID] = storedFile{data: append([]byte(nil), data...), reported: reported}
}

// getFile answers getFile: the file's path and size, or the 400 Telegram
// gives for an id it does not know.
func (s *Server) getFile(w http.ResponseWriter, params map[string]json.RawMessage) {
	var id string
	_ = json.Unmarshal(params["file_id"], &id)
	s.mu.Lock()
	f, ok := s.files[id]
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusBadRequest, "Bad Request: invalid file_id", 0)
		return
	}
	res := map[string]any{"file_id": id, "file_unique_id": id, "file_path": filePrefix + id}
	if f.reported >= 0 {
		res["file_size"] = f.reported
	}
	writeOK(w, res)
}

// serveFile serves the file route; rest is what follows "/file/bot": the
// token, a slash and the file_path.
func (s *Server) serveFile(w http.ResponseWriter, rest string) {
	token, path, _ := strings.Cut(rest, "/")
	if token != s.token {
		writeErr(w, http.StatusUnauthorized, "Unauthorized", 0)
		return
	}
	id, found := strings.CutPrefix(path, filePrefix)
	s.mu.Lock()
	s.calls["file"]++
	f, ok := s.files[id]
	s.mu.Unlock()
	if !found || !ok {
		writeErr(w, http.StatusNotFound, "Not Found", 0)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(f.data)
}
