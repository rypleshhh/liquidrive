package web

import (
	"errors"
	"reflect"

	"github.com/rypleshhh/liquidrive/internal/explorer"
)

// temporaryBuild — заглушка вместо explorer.Build, пока построитель пишется отдельно
// (notes, задание 1). Понимает только модель; на любые другие условия отвечает ошибкой,
// а не игнорирует их. Удаляется вместе с подключением explorer.Build.
func temporaryBuild(cols explorer.Columns, f explorer.Filter) (explorer.Query, error) {
	if f.Brand == "" || f.Model == "" {
		return explorer.Query{}, errors.New("укажите модель, например lada/vesta")
	}
	if (f.Sort != "" && f.Sort != "price") || !reflect.DeepEqual(f, explorer.Filter{Brand: f.Brand, Model: f.Model, Sort: f.Sort}) {
		return explorer.Query{}, errors.New("пока работает только выбор модели: остальные фильтры появятся вместе с построителем")
	}
	return explorer.Query{
		Where:   cols.Brand + " = @brand AND " + cols.Model + " = @model",
		OrderBy: cols.Price + ", " + cols.ID,
		Args:    map[string]any{"brand": f.Brand, "model": f.Model},
	}, nil
}
