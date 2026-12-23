package desktop

// Inventory is a single local snapshot. Partial means some applications
// could not be inspected. Even a complete list covers only AT-SPI clients.
type Inventory struct {
	Windows        []Window
	Partial        bool
	ShortcutPortal bool
}

// Window is for selection from this inventory only. The display hint and
// PID are never addresses, and these references never authorize actions.
type Window struct {
	App    string
	PID    uint32
	Active bool
	windowRef
}

// Controls separates explicitly enabled controls from those whose
// availability is uncertain. Neither group implies permission to act.
type Controls struct {
	Enabled, Unconfirmed Counts
}

type Counts struct {
	Fields, Buttons, Toggles int
}
