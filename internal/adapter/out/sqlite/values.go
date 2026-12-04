package sqlite

import (
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"time"

	"github.com/manab-pr/dolphin/internal/domain"
)

// Values go into the database through these functions and come out
// through the scan destinations below.

func idArg(id domain.ID) string { return id.String() }

func nullIDArg(id *domain.ID) any {
	if id == nil {
		return nil
	}
	return id.String()
}

func timeArg(t time.Time) int64 { return t.UnixMicro() }

func nullTimeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMicro()
}

func listArg(list []string) (string, error) {
	if list == nil {
		list = []string{}
	}
	return jsonText(list)
}

func jsonText(v any) (string, error) {
	raw, err := json.Marshal(v)
	return string(raw), err
}

// idDest scans UUID text into an ID.
type idDest struct{ id *domain.ID }

func (d idDest) Scan(src any) error {
	s, err := text(src)
	if err != nil {
		return err
	}
	return d.id.UnmarshalText([]byte(s))
}

// nullIDDest scans UUID text or NULL into an optional ID.
type nullIDDest struct{ id **domain.ID }

func (d nullIDDest) Scan(src any) error {
	if src == nil {
		*d.id = nil
		return nil
	}
	var id domain.ID
	if err := (idDest{&id}).Scan(src); err != nil {
		return err
	}
	*d.id = &id
	return nil
}

// timeDest scans Unix microseconds into a UTC time.
type timeDest struct{ t *time.Time }

func (d timeDest) Scan(src any) error {
	v, ok := src.(int64)
	if !ok {
		return fmt.Errorf("time column holds %T, want an integer", src)
	}
	*d.t = time.UnixMicro(v).UTC()
	return nil
}

// nullTimeDest scans Unix microseconds or NULL into an optional time.
type nullTimeDest struct{ t **time.Time }

func (d nullTimeDest) Scan(src any) error {
	if src == nil {
		*d.t = nil
		return nil
	}
	var t time.Time
	if err := (timeDest{&t}).Scan(src); err != nil {
		return err
	}
	*d.t = &t
	return nil
}

// jsonDest scans JSON text into a value, such as a tag list.
type jsonDest struct{ v any }

func (d jsonDest) Scan(src any) error {
	s, err := text(src)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(s), d.v)
}

func text(src any) (string, error) {
	switch v := src.(type) {
	case string:
		return v, nil
	case []byte:
		return string(v), nil
	}
	return "", fmt.Errorf("text column holds %T", src)
}

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
