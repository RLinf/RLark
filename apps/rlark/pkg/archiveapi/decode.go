package archiveapi

import (
	"encoding/json"
	"io"
	"net/http"
)

// DecodeRequest bounds the body and rejects misspelled or unsupported fields
// instead of silently changing query or restore intent.
func DecodeRequest(w http.ResponseWriter, r *http.Request, out any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1024*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return ErrInvalid
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return ErrInvalid
	}
	return nil
}
