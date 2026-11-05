// Package vehicle — общий словарь признаков машины. Архив Drom и живая выдача пишут одни и те же
// признаки по-разному («АКПП» и «автомат», «4WD» и «полный»); здесь они сводятся к одним значениям,
// которые хранятся в базе и по которым фильтрует Explorer.
package vehicle

import (
	"regexp"
	"strconv"
	"strings"
)

// Transmission — тип коробки передач.
type Transmission string

const (
	Manual    Transmission = "manual"
	Automatic Transmission = "automatic"
	CVT       Transmission = "cvt"
	Robot     Transmission = "robot"
	Reducer   Transmission = "reducer" // редуктор электромобиля
)

// Fuel — тип двигателя.
type Fuel string

const (
	Petrol   Fuel = "petrol"
	Diesel   Fuel = "diesel"
	Hybrid   Fuel = "hybrid"
	Electric Fuel = "electric"
	Gas      Fuel = "gas" // газ, ГБО, газ/бензин
)

// Drive — привод.
type Drive string

const (
	FWD Drive = "fwd"
	RWD Drive = "rwd"
	AWD Drive = "awd"
)

// Body — тип кузова. Число дверей не различается.
type Body string

const (
	Sedan       Body = "sedan"
	Hatchback   Body = "hatchback"
	Liftback    Body = "liftback"
	Wagon       Body = "wagon"
	SUV         Body = "suv"
	Minivan     Body = "minivan"
	Coupe       Body = "coupe"
	Pickup      Body = "pickup"
	Convertible Body = "convertible"
	Commercial  Body = "commercial" // грузовики, автобусы, фургоны
)

// Seller — тип продавца.
type Seller string

const (
	Private Seller = "private"
	Dealer  Seller = "dealer"
)

// Подписи архива и выдачи. Пустое значение — подпись известна, но признака не несёт:
// «двигатель посередине» говорит о компоновке, а не о приводе.
var (
	transmissions = map[string]Transmission{
		"МКПП": Manual, "механика": Manual,
		"АКПП": Automatic, "автомат": Automatic,
		"CVT": CVT, "вариатор": CVT,
		"РКПП": Robot, "робот": Robot,
		"редуктор": Reducer,
	}
	fuels = map[string]Fuel{
		"бензин": Petrol, "дизель": Diesel, "гибрид": Hybrid, "электро": Electric,
		"газ": Gas, "ГБО": Gas, "газ/бензин": Gas,
	}
	drives = map[string]Drive{
		"передний": FWD, "задний": RWD, "4WD": AWD, "полный": AWD,
		"двигатель посередине (MID)": "",
	}
	bodies = map[string]Body{
		"седан":          Sedan,
		"хэтчбек":        Hatchback,
		"хэтчбек 3 дв.":  Hatchback,
		"хэтчбек 5 дв.":  Hatchback,
		"лифтбек":        Liftback,
		"универсал":      Wagon,
		"джип/suv 3 дв.": SUV,
		"джип/suv 5 дв.": SUV,
		"минивэн":        Minivan,
		"купе":           Coupe,
		"пикап":          Pickup,
		"открытый":       Convertible,
		// кузова грузовиков и автобусов
		"открытый кузов": Commercial, "бортовой грузовик": Commercial, "автобус": Commercial,
		"цельнометаллический фургон": Commercial, "фургон": Commercial, "шасси": Commercial,
		"седельный тягач": Commercial,
	}
	sellers = map[string]Seller{"Частное лицо": Private, "Собственник": Private, "Фирма": Dealer}

	// Коды типа кузова в выдаче Drom (frameType). Известны только встреченные.
	dromFrameTypes = map[int]Body{3: Wagon, 10: Sedan}
)

// ParseTransmission разбирает подпись коробки из архива или выдачи. ok = false — подпись незнакома.
func ParseTransmission(s string) (Transmission, bool) { return lookup(transmissions, s) }

// ParseFuel разбирает подпись типа двигателя.
func ParseFuel(s string) (Fuel, bool) { return lookup(fuels, s) }

// ParseDrive разбирает подпись привода.
func ParseDrive(s string) (Drive, bool) { return lookup(drives, s) }

// ParseSeller разбирает тип продавца из архива.
func ParseSeller(s string) (Seller, bool) { return lookup(sellers, s) }

// ParseBodies сводит список кузовов из архива к одному. Если подписи указывают на разные кузова,
// кузов неизвестен (""), но ok = true: это не ошибка разбора.
func ParseBodies(names []string) (Body, bool) {
	var out Body
	mixed := false
	for i, n := range names {
		b, ok := lookup(bodies, n)
		if !ok {
			return "", false // незнакомая подпись важнее разнобоя: её покажет счётчик несопоставленных
		}
		if i > 0 && b != out {
			mixed = true
		}
		out = b
	}
	if mixed {
		return "", true
	}
	return out, true
}

// BodyFromDromFrameType — кузов по коду frameType из выдачи. ok = false — код незнаком.
func BodyFromDromFrameType(code int) (Body, bool) {
	b, ok := dromFrameTypes[code]
	return b, ok
}

func lookup[T ~string](m map[string]T, s string) (T, bool) {
	v, ok := m[strings.TrimSpace(s)]
	return v, ok
}

// Features — признаки из атрибутов выдачи Drom: «1.6 л (106 л.с.)», «бензин», «механика», «передний».
type Features struct {
	Transmission  Transmission
	Fuel          Fuel
	Drive         Drive
	EngineVolumeL *float64
	PowerHP       *int
}

var engineRe = regexp.MustCompile(`^(\d+(?:\.\d+)?) л(?: \((\d+) л\.с\.\))?$`)

// ParseDromAttributes разбирает атрибуты объявления из выдачи. Пробег разбирает пакет drom,
// здесь он пропускается. unknown — атрибуты, которые не удалось узнать.
func ParseDromAttributes(attrs []string) (f Features, unknown []string) {
	for _, a := range attrs {
		a = strings.TrimSpace(a)
		switch {
		case strings.HasSuffix(a, "км"): // пробег
		case engineRe.MatchString(a):
			m := engineRe.FindStringSubmatch(a)
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				f.EngineVolumeL = &v
			}
			if m[2] != "" {
				if p, err := strconv.Atoi(m[2]); err == nil {
					f.PowerHP = &p
				}
			}
		default:
			if t, ok := ParseTransmission(a); ok {
				f.Transmission = t
			} else if fu, ok := ParseFuel(a); ok {
				f.Fuel = fu
			} else if d, ok := ParseDrive(a); ok {
				f.Drive = d
			} else {
				unknown = append(unknown, a)
			}
		}
	}
	return f, unknown
}
