package main

import (
	"errors"
	"strings"
)

// Observation is one OBX row in a form ready for display.
type Observation struct {
	SetID  string
	Type   string // NM, ST, CWE, NA, ...
	Code   string // OBX-3.1, e.g. 150021
	Name   string // OBX-3.2, e.g. MDC_PRESS_BLD_NONINV_SYS
	SubID  string // OBX-4 containment path, e.g. 1.3.1.150021
	Value  string
	Unit   string
	Range  string
	Flag   string
	Status string // F confirmed, P not confirmed
	Time   string // OBX-14 YYYYMMDDHHMMSS
}

// ORU is the subset of an ORU^R01 / ORU^R40 message this tool uses.
type ORU struct {
	MsgType    string // ORU^R01
	Trigger    string // R01 / R40
	ControlID  string
	MsgTime    string
	Version    string
	SendingApp string
	SendingFac string

	PatientID string // PID-3
	VisitID   string // PV1-19
	LastName  string
	FirstName string
	DOB       string
	Sex       string

	Dept     string
	Bed      string
	DeviceID string
	DeviceIP string

	OBRCode string // 25985 periodic, 25986 aperiodic, 196616 alarm
	OBRName string
	OBRTime string
	Kind    string // periodic | aperiodic | alarm | other

	Obs []Observation
}

// PatientName returns "Last First" with empty parts dropped.
func (o *ORU) PatientName() string {
	return strings.TrimSpace(o.LastName + " " + o.FirstName)
}

// Expected length of a patient ID and of a visit number, set once from the
// config at startup. 0 = not checked.
var patientIDLen, visitIDLen int

// HasPatient reports whether the message names a patient or a visit.
func (o *ORU) HasPatient() bool {
	return o.PatientID != "" || o.VisitID != ""
}

// fixIDs repairs a number that was scanned into the wrong field on the
// monitor, going by its length: a value with the length of a visit number in
// the patient ID field (or the other way round) is moved or swapped. A value
// that fits neither length stays where it is.
func (o *ORU) fixIDs() {
	if patientIDLen == visitIDLen {
		return
	}
	pWrong := visitIDLen > 0 && len(o.PatientID) == visitIDLen
	vWrong := patientIDLen > 0 && len(o.VisitID) == patientIDLen
	if pWrong && (o.VisitID == "" || vWrong) || vWrong && (o.PatientID == "" || pWrong) {
		o.PatientID, o.VisitID = o.VisitID, o.PatientID
	}
}

// ExtractORU maps a parsed message onto the ORU model. Non-ORU messages are
// returned with Kind "other" so the caller can decide what to do with them.
func ExtractORU(m *Message) (*ORU, error) {
	msh := m.Segment("MSH")
	if msh == nil {
		return nil, errors.New("missing MSH segment")
	}
	o := &ORU{
		MsgType:    Comp(msh.Field(9), 1) + "^" + Comp(msh.Field(9), 2),
		Trigger:    Comp(msh.Field(9), 2),
		ControlID:  msh.Field(10),
		MsgTime:    msh.Field(7),
		Version:    msh.Field(12),
		SendingApp: Comp(msh.Field(3), 1),
		SendingFac: Comp(msh.Field(4), 1),
	}
	if pid := m.Segment("PID"); pid != nil {
		o.PatientID = Comp(pid.Field(3), 1)
		o.LastName = Comp(pid.Field(5), 1)
		o.FirstName = Comp(pid.Field(5), 2)
		o.DOB = pid.Field(7)
		o.Sex = pid.Field(8)
	}
	if pv1 := m.Segment("PV1"); pv1 != nil {
		loc := pv1.Field(3)
		o.Dept = Comp(loc, 1)
		o.Bed = Comp(loc, 3)
		fac := Comp(loc, 4)
		o.DeviceID = Sub(fac, 1)
		o.DeviceIP = Sub(fac, 2)
		o.VisitID = Comp(pv1.Field(19), 1)
	}
	if obr := m.Segment("OBR"); obr != nil {
		o.OBRCode = strings.TrimSpace(Comp(obr.Field(4), 1))
		o.OBRName = strings.TrimSpace(Comp(obr.Field(4), 2))
		o.OBRTime = obr.Field(7)
	}
	switch {
	case o.Trigger == "R40":
		o.Kind = "alarm"
	case o.OBRCode == "25985":
		o.Kind = "periodic"
	case o.OBRCode == "25986":
		o.Kind = "aperiodic"
	default:
		o.Kind = "other"
	}
	o.fixIDs()
	for _, obx := range m.All("OBX") {
		ob := Observation{
			SetID:  obx.Field(1),
			Type:   obx.Field(2),
			Code:   strings.TrimSpace(Comp(obx.Field(3), 1)),
			Name:   strings.TrimSpace(Comp(obx.Field(3), 2)),
			SubID:  obx.Field(4),
			Value:  obx.Field(5),
			Range:  obx.Field(7),
			Flag:   obx.Field(8),
			Status: obx.Field(11),
			Time:   obx.Field(14),
		}
		// Coded values (CWE/CE) carry code^name^system; show the name.
		if (ob.Type == "CWE" || ob.Type == "CE") && Comp(ob.Value, 2) != "" {
			ob.Value = Comp(ob.Value, 2)
		}
		ob.Unit = Comp(obx.Field(6), 2)
		if ob.Unit == "" {
			ob.Unit = Comp(obx.Field(6), 1)
		}
		o.Obs = append(o.Obs, ob)
	}
	return o, nil
}
