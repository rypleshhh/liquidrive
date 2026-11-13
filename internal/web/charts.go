package web

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// Параметры графиков ECharts собираются на сервере и попадают в страницу JSON-ом
// в data-option; static/app.js только передаёт их в echarts.init. Подсказки рисуются
// на canvas (renderMode richText): HTML-подсказки ECharts требуют inline-стилей, а CSP их запрещает.

type chartSet struct {
	Scatter, Age, Histogram string
}

func chartJSON(option map[string]any) string {
	b, err := json.Marshal(option)
	if err != nil {
		panic(fmt.Sprintf("web: chart option: %v", err)) // опции собираются из чисел и строк
	}
	return string(b)
}

func base(xName, yName string) map[string]any {
	return map[string]any{
		"animation": false,
		"grid":      map[string]any{"left": 64, "right": 16, "top": 32, "bottom": 48},
		"tooltip":   map[string]any{"renderMode": "richText"},
		"legend":    map[string]any{"top": 0},
		"xAxis":     map[string]any{"name": xName, "nameLocation": "middle", "nameGap": 28},
		"yAxis":     map[string]any{"name": yName, "nameLocation": "middle", "nameGap": 48, "scale": true},
	}
}

func thousands(v float64) float64 { return math.Round(v/100) / 10 } // в тысячах, до сотен

// scatterChart — цена и пробег, частники и дилеры отдельными сериями.
func scatterChart(points []explorer.Point) string {
	private, dealer := [][2]float64{}, [][2]float64{}
	for _, p := range points {
		pt := [2]float64{thousands(float64(p.MileageKm)), thousands(float64(p.PriceRub))}
		if p.Dealer {
			dealer = append(dealer, pt)
		} else {
			private = append(private, pt)
		}
	}
	o := base("Пробег, тыс. км", "Цена, тыс. ₽")
	o["xAxis"].(map[string]any)["type"] = "value"
	o["yAxis"].(map[string]any)["type"] = "value"
	o["series"] = []map[string]any{
		{"name": "частники", "type": "scatter", "symbolSize": 4, "large": true, "data": private},
		{"name": "дилеры", "type": "scatter", "symbolSize": 4, "large": true, "data": dealer},
	}
	return chartJSON(o)
}

// ageChart — цена по возрасту: «ящики» 25–75 %, усы 5–95 %.
func ageChart(boxes []explorer.AgeBox) string {
	ages := make([]string, len(boxes))
	data := make([][5]float64, len(boxes))
	counts := make([]int64, len(boxes))
	for i, b := range boxes {
		ages[i] = fmt.Sprint(b.Age)
		for j, v := range b.Q {
			data[i][j] = thousands(v)
		}
		counts[i] = b.Count
	}
	o := base("Возраст, лет", "Цена, тыс. ₽")
	o["legend"] = map[string]any{"show": false}
	o["xAxis"].(map[string]any)["type"] = "category"
	o["xAxis"].(map[string]any)["data"] = ages
	o["yAxis"].(map[string]any)["type"] = "value"
	o["series"] = []map[string]any{{"name": "цена", "type": "boxplot", "data": data}}
	return chartJSON(o)
}

// histogramChart — распределение цены, частники и дилеры столбиками друг на друге.
func histogramChart(h explorer.Histogram) string {
	labels := make([]string, len(h.Private))
	for i := range labels {
		from := h.From + float64(i)*h.Width
		labels[i] = fmt.Sprintf("%.0f–%.0f", thousands(from), thousands(from+h.Width))
	}
	o := base("Цена, тыс. ₽", "Объявлений")
	o["xAxis"].(map[string]any)["type"] = "category"
	o["xAxis"].(map[string]any)["data"] = labels
	o["yAxis"].(map[string]any)["type"] = "value"
	o["yAxis"].(map[string]any)["scale"] = false
	o["series"] = []map[string]any{
		{"name": "частники", "type": "bar", "stack": "all", "data": h.Private},
		{"name": "дилеры", "type": "bar", "stack": "all", "data": h.Dealer},
	}
	return chartJSON(o)
}
