package memory_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/app/port/porttest"
)

func TestAccessStoreContract(t *testing.T) {
	porttest.RunAccessStore(t, func(*testing.T) porttest.AccessStore {
		return memory.NewStore()
	})
}

func TestRecordStoreContract(t *testing.T) {
	porttest.RunRecordStore(t, func(*testing.T) porttest.RecordStore {
		return memory.NewStore()
	})
}

func TestNoteMemoryContract(t *testing.T) {
	porttest.RunNoteMemory(t, func(*testing.T) port.NoteMemory { return memory.NewNoteMemory() })
}
