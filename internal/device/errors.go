package device

import "fmt"

// ErrorCode is one heat pump error from the service manual's error code table
// (WH-SDC03/05E3E5, PAPAMY1209153CE, 16.4): Text is "Abnormality/Protection
// control", Check is "Primary location to verify". Raw is the value the ESP
// reports in registers 20 (current) and 24 (last) for it; 0 means that value
// has not been seen on the bus yet, so the code cannot be recognised.
type ErrorCode struct {
	Code  string `json:"code"`
	Text  string `json:"text"`
	Raw   int    `json:"raw"`
	Check string `json:"check"`
}

// ErrorCodes lists every error in the manual, in its order (H00, "no
// abnormality detected", is the 0 value). Known raw values: H72 = 38 and
// H76 = 156 (seen on the bus, firmware protocol.cpp).
var ErrorCodes = []ErrorCode{
	{"H12", "Indoor/Outdoor capacity unmatched", 0, "Indoor/outdoor connection wire; indoor/outdoor PCB; specification and combination table in catalogue"},
	{"H15", "Outdoor compressor temperature sensor abnormality", 0, "Compressor temperature sensor (defective or disconnected)"},
	{"H23", "Indoor refrigerant liquid temperature sensor abnormality", 0, "Refrigerant liquid temperature sensor (defective or disconnected)"},
	{"H42", "Compressor low pressure abnormality", 0, "Outdoor pipe temperature sensor; clogged expansion valve or strainer; insufficient refrigerant; outdoor PCB; compressor"},
	{"H62", "Water flow switch abnormality", 0, "Water flow switch"},
	{"H64", "Refrigerant high pressure abnormality", 0, "Outdoor high pressure sensor (defective or disconnected)"},
	{"H70", "Back-up heater OLP abnormality", 0, "Back-up heater OLP (disconnection or activated)"},
	{"H72", "Tank sensor abnormal", 38, "Tank sensor"},
	{"H76", "Indoor - control panel communication abnormality", 156, "Indoor - control panel (defective or disconnected)"},
	{"H90", "Indoor/outdoor abnormal communication", 0, "Internal/external cable connections; indoor/outdoor PCB"},
	{"H91", "Tank heater OLP abnormality", 0, "Tank heater OLP (disconnection or activated)"},
	{"H95", "Indoor/Outdoor wrong connection", 0, "Indoor/outdoor supply voltage"},
	{"H98", "Outdoor high pressure overload protection", 0, "Outdoor high pressure sensor; water pump or water leakage; clogged expansion valve or strainer; excess refrigerant; outdoor PCB"},
	{"H99", "Indoor heat exchanger freeze prevention", 0, "Indoor heat exchanger; refrigerant shortage"},
	{"F12", "Pressure switch activate", 0, "Pressure switch"},
	{"F14", "Outdoor compressor abnormal revolution", 0, "Outdoor compressor"},
	{"F15", "Outdoor fan motor lock abnormality", 0, "Outdoor PCB; outdoor fan motor"},
	{"F16", "Total running current protection", 0, "Excess refrigerant; outdoor PCB"},
	{"F20", "Outdoor compressor overheating protection", 0, "Compressor tank temperature sensor; clogged expansion valve or strainer; insufficient refrigerant; outdoor PCB; compressor"},
	{"F22", "IPM (power transistor) overheating protection", 0, "Improper heat exchange; IPM (power transistor)"},
	{"F23", "Outdoor Direct Current (DC) peak detection", 0, "Outdoor PCB; compressor"},
	{"F24", "Refrigeration cycle abnormality", 0, "Insufficient refrigerant; outdoor PCB; compressor low compression"},
	{"F25", "Cooling/Heating cycle changeover abnormality", 0, "4-way valve; V-coil"},
	{"F27", "Pressure switch abnormality", 0, "Pressure switch"},
	{"F36", "Outdoor air temperature sensor abnormality", 0, "Outdoor air temperature sensor (defective or disconnected)"},
	{"F37", "Indoor water inlet temperature sensor abnormality", 0, "Water inlet temperature sensor (defective or disconnected)"},
	{"F40", "Outdoor discharge pipe temperature sensor abnormality", 0, "Outdoor discharge pipe temperature sensor (defective or disconnected)"},
	{"F41", "PFC control", 0, "Voltage at PFC"},
	{"F42", "Outdoor heat exchanger temperature sensor abnormality", 0, "Outdoor heat exchanger temperature sensor (defective or disconnected)"},
	{"F43", "Outdoor defrost sensor abnormality", 0, "Outdoor defrost sensor (defective or disconnected)"},
	{"F45", "Indoor water outlet temperature sensor abnormality", 0, "Water outlet temperature sensor (defective or disconnected)"},
	{"F46", "Outdoor Current Transformer open circuit", 0, "Insufficient refrigerant; outdoor PCB; compressor low"},
	{"F48", "Outdoor EVA outlet temperature sensor abnormality", 0, "Outdoor EVA outlet temperature sensor (defective or disconnected)"},
	{"F49", "Outdoor bypass outlet temperature sensor abnormality", 0, "Outdoor bypass outlet temperature sensor (defective or disconnected)"},
	{"F95", "Cooling high pressure overload protection", 0, "Outdoor high pressure sensor; water pump or water leakage; clogged expansion valve or strainer; excess refrigerant; outdoor PCB"},
}

// ErrorByCode finds a code such as "H76".
func ErrorByCode(code string) (ErrorCode, bool) {
	for _, e := range ErrorCodes {
		if e.Code == code {
			return e, true
		}
	}
	return ErrorCode{}, false
}

// ErrorByRaw finds the code the ESP reports as raw (0 is "no error").
func ErrorByRaw(raw int) (ErrorCode, bool) {
	if raw == 0 {
		return ErrorCode{}, false
	}
	for _, e := range ErrorCodes {
		if e.Raw == raw {
			return e, true
		}
	}
	return ErrorCode{}, false
}

// DescribeError names a raw error value: "H76 Indoor - control panel
// communication abnormality", or "code 77" when it is not identified yet.
func DescribeError(raw int) string {
	if e, ok := ErrorByRaw(raw); ok {
		return e.Code + " " + e.Text
	}
	return fmt.Sprintf("code %d", raw)
}
