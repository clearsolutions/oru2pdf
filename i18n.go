package main

// texts holds every fixed label printed in a PDF. Parameter names and units
// come from the HL7 message and are not translated; file names keep the
// English kind (periodic / aperiodic / alarm).
type texts struct {
	Title, Generated, Initial, Final, Current            string // Generated: %s time, %s/%s source; Current: from, to
	PatientID, VisitID, Name, DOB, Sex, DeptBed, Device  string
	Time, Parameter, Value, Unit, Range, Flag            string
	Periodic, Aperiodic, Alarm, Other, Message, Waveform string // Message: type, control ID, sent; Waveform: %d samples
}

var languages = map[string]texts{
	"en": {
		Title: "Patient monitoring report", Generated: "Generated %s   -   source %s/%s",
		Initial: "Initial report", Final: "Final report", Current: "Current values from %s to %s",
		PatientID: "Patient ID", VisitID: "Visit number", Name: "Name", DOB: "Date of birth", Sex: "Sex", DeptBed: "Department / bed", Device: "Device",
		Time: "Time", Parameter: "Parameter", Value: "Value", Unit: "Unit", Range: "Range", Flag: "Flag",
		Periodic: "PERIODIC", Aperiodic: "APERIODIC", Alarm: "ALARM", Other: "OTHER",
		Message: "Message %s  control ID %s  sent %s", Waveform: "waveform (%d samples)",
	},
	"fr": {
		Title: "Rapport de surveillance du patient", Generated: "Généré le %s   -   source %s/%s",
		Initial: "Rapport initial", Final: "Rapport final", Current: "Valeurs actuelles du %s au %s",
		PatientID: "ID patient", VisitID: "N° de séjour", Name: "Nom", DOB: "Date de naissance", Sex: "Sexe", DeptBed: "Service / lit", Device: "Appareil",
		Time: "Heure", Parameter: "Paramètre", Value: "Valeur", Unit: "Unité", Range: "Plage", Flag: "Ind.",
		Periodic: "PÉRIODIQUE", Aperiodic: "APÉRIODIQUE", Alarm: "ALARME", Other: "AUTRE",
		Message: "Message %s  ID de contrôle %s  envoyé le %s", Waveform: "courbe (%d échantillons)",
	},
	"nl": {
		Title: "Patiëntbewakingsrapport", Generated: "Aangemaakt op %s   -   bron %s/%s",
		Initial: "Eerste rapport", Final: "Eindrapport", Current: "Actuele waarden van %s tot %s",
		PatientID: "Patiënt-ID", VisitID: "Verblijfsnummer", Name: "Naam", DOB: "Geboortedatum", Sex: "Geslacht", DeptBed: "Afdeling / bed", Device: "Toestel",
		Time: "Tijd", Parameter: "Parameter", Value: "Waarde", Unit: "Eenheid", Range: "Bereik", Flag: "Vlag",
		Periodic: "PERIODIEK", Aperiodic: "APERIODIEK", Alarm: "ALARM", Other: "ANDERE",
		Message: "Bericht %s  controle-ID %s  verzonden op %s", Waveform: "curve (%d samples)",
	},
}

// T is the active language, set once from the config at startup.
var T = languages["en"]

func (t texts) kind(k string) string {
	switch k {
	case "periodic":
		return t.Periodic
	case "aperiodic":
		return t.Aperiodic
	case "alarm":
		return t.Alarm
	}
	return t.Other
}
