package vehicle

import (
	"reflect"
	"testing"
)

// Все значения, которые встречаются в архиве Drom 2007–2025 (проверено запросом по 12,1 млн строк),
// и подписи живой выдачи.
func TestParseKnownValues(t *testing.T) {
	transmissions := map[string]Transmission{
		"АКПП": Automatic, "МКПП": Manual, "CVT": CVT, "РКПП": Robot, "редуктор": Reducer,
		"автомат": Automatic, "механика": Manual, "вариатор": CVT, "робот": Robot,
	}
	for in, want := range transmissions {
		if got, ok := ParseTransmission(in); !ok || got != want {
			t.Errorf("ParseTransmission(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	fuels := map[string]Fuel{
		"бензин": Petrol, "дизель": Diesel, "электро": Electric, "газ": Gas, "газ/бензин": Gas,
		"ГБО": Gas, "гибрид": Hybrid,
	}
	for in, want := range fuels {
		if got, ok := ParseFuel(in); !ok || got != want {
			t.Errorf("ParseFuel(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	drives := map[string]Drive{"передний": FWD, "4WD": AWD, "задний": RWD, "двигатель посередине (MID)": ""}
	for in, want := range drives {
		if got, ok := ParseDrive(in); !ok || got != want {
			t.Errorf("ParseDrive(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	sellers := map[string]Seller{"Частное лицо": Private, "Собственник": Private, "Фирма": Dealer}
	for in, want := range sellers {
		if got, ok := ParseSeller(in); !ok || got != want {
			t.Errorf("ParseSeller(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"седан", "джип/suv 5 дв.", "хэтчбек 5 дв.", "универсал", "минивэн", "лифтбек",
		"джип/suv 3 дв.", "хэтчбек 3 дв.", "купе", "пикап", "открытый кузов", "бортовой грузовик", "автобус",
		"открытый", "цельнометаллический фургон", "шасси", "фургон", "седельный тягач", "хэтчбек"} {
		if b, ok := ParseBodies([]string{in}); !ok || b == "" {
			t.Errorf("ParseBodies(%q) = %q, %v", in, b, ok)
		}
	}
	if got, ok := ParseTransmission(" автомат "); !ok || got != Automatic {
		t.Errorf("surrounding spaces must be ignored: %q, %v", got, ok)
	}
	for _, in := range []string{"", "АКП"} {
		if _, ok := ParseTransmission(in); ok {
			t.Errorf("ParseTransmission(%q): want unknown", in)
		}
	}
}

func TestParseBodies(t *testing.T) {
	tests := []struct {
		in   []string
		want Body
		ok   bool
	}{
		{nil, "", true},
		{[]string{"хэтчбек 3 дв.", "хэтчбек 5 дв."}, Hatchback, true},
		{[]string{"седан", "универсал"}, "", true},
		{[]string{"седан", "кабриолет"}, "", false},
		{[]string{"седан", "универсал", "кабриолет"}, "", false}, // от порядка не зависит
	}
	for _, tt := range tests {
		if got, ok := ParseBodies(tt.in); got != tt.want || ok != tt.ok {
			t.Errorf("ParseBodies(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
	if b, ok := BodyFromDromFrameType(10); !ok || b != Sedan {
		t.Errorf("frameType 10 = %q, %v", b, ok)
	}
	if _, ok := BodyFromDromFrameType(99); ok {
		t.Error("frameType 99: want unknown")
	}
}

func TestParseDromAttributes(t *testing.T) {
	f, unknown := ParseDromAttributes([]string{"2.5 л (181 л.с.)", "бензин", "АКПП", "4WD", "103 487 км", "левый руль"})
	vol, hp := 2.5, 181
	want := Features{Transmission: Automatic, Fuel: Petrol, Drive: AWD, EngineVolumeL: &vol, PowerHP: &hp}
	if !reflect.DeepEqual(f, want) {
		t.Errorf("features = %+v, want %+v", f, want)
	}
	if !reflect.DeepEqual(unknown, []string{"левый руль"}) {
		t.Errorf("unknown = %q", unknown)
	}

	f, unknown = ParseDromAttributes([]string{"1.6 л", "механика"})
	if f.EngineVolumeL == nil || *f.EngineVolumeL != 1.6 || f.PowerHP != nil || f.Transmission != Manual || unknown != nil {
		t.Errorf("volume without power: %+v, unknown %q", f, unknown)
	}
}

func TestRegions(t *testing.T) {
	tests := []struct {
		name   string
		code   int16
		abroad bool
		ok     bool
	}{
		{"Москва", 77, false, true},
		{"Московская область", 50, false, true},
		{"Республика Башкортостан", 2, false, true},
		{"Республика Крым", 102, false, true},
		{"Севастополь", 102, false, true},
		{"Новосибирск", 54, false, true},
		{"Екатеринбург", 66, false, true},
		{"Казань", 16, false, true},
		{"Минск", 0, true, true},
		{"Алматы", 0, true, true},
		{"Нарния", 0, false, false},
	}
	for _, tt := range tests {
		code, abroad, ok := RegionByName(tt.name)
		if code != tt.code || abroad != tt.abroad || ok != tt.ok {
			t.Errorf("RegionByName(%q) = %d, %v, %v; want %d, %v, %v", tt.name, code, abroad, ok, tt.code, tt.abroad, tt.ok)
		}
	}
	if n, ok := RegionName(16); !ok || n != "Республика Татарстан" {
		t.Errorf("RegionName(16) = %q, %v", n, ok)
	}
	// каждое название однозначно указывает на код
	seen := map[string]int16{}
	for code, name := range regionNames {
		if prev, dup := seen[name]; dup {
			t.Errorf("region name %q used by %d and %d", name, prev, code)
		}
		seen[name] = code
	}
}
