package db_test

import (
	"github.com/nwverse/persona/server/internal/assistant/todo/statestore"
	"github.com/nwverse/persona/server/internal/db"
)

func init() {
	db.SetTestTodoStateMachine(statestore.Machine{})
}
