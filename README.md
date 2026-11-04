# Liquidrive

Аналитика вторичного авторынка: история объявлений, рыночные срезы, экономика сделки для перекупа.

Сейчас реализован импорт архива объявлений Drom за 2007–2025 годы в PostgreSQL. Архив служит базой для бенчмарков запросов и baseline-моделей цены.

## Требования

- Go 1.27
- PostgreSQL 18
- [goose](https://github.com/pressly/goose): `go install github.com/pressly/goose/v3/cmd/goose@latest`
- [uv](https://docs.astral.sh/uv/) для ноутбуков в `ml/`

## База данных

```sql
CREATE ROLE liquidrive LOGIN PASSWORD '...';
CREATE DATABASE liquidrive OWNER liquidrive;
```

Пароль хранится в pgpass (`%APPDATA%\postgresql\pgpass.conf` на Windows, `~/.pgpass` на Linux), поэтому строки подключения в `.env` его не содержат:

```
localhost:5432:*:liquidrive:<пароль>
```

На Windows PostgreSQL можно запустить без установщика, из [zip-сборки EDB](https://www.enterprisedb.com/download-postgresql-binaries):

```powershell
initdb -D C:\pgdata\liquidrive -U postgres -W --auth=scram-sha-256 -E UTF8 --locale=C --locale-provider=builtin --builtin-locale=C.UTF-8
pg_ctl -D C:\pgdata\liquidrive -l C:\pgdata\liquidrive.log start
```

## Конфигурация

```
cp .env.example .env
```

| Переменная | Назначение |
|---|---|
| `DATABASE_URL` | подключение к PostgreSQL |
| `DROM_ARCHIVE_CSV` | путь к CSV архива Drom |
| `GOOSE_DRIVER`, `GOOSE_DBSTRING`, `GOOSE_MIGRATION_DIR` | настройки goose, он читает `.env` сам |

`liquidrive` читает только переменные окружения. Загрузить `.env` в текущую сессию:

```bash
set -a; . ./.env; set +a
```

```powershell
Get-Content .env | Where-Object { $_ -match '^\w+=' } | ForEach-Object { $k, $v = $_ -split '=', 2; Set-Item "env:$k" $v }
```

## Импорт архива Drom

Датасет [zavzyatiy/cars_from_drom.ru_archive_2007-2025](https://huggingface.co/datasets/zavzyatiy/cars_from_drom.ru_archive_2007-2025) распространяется по лицензии LGPL-3.0. Нужен файл `drom_archive_2007-2025_full_27-07-2025.csv` (5,4 ГБ):

```bash
curl -L -C - -o drom_archive_2007-2025_full_27-07-2025.csv \
  https://huggingface.co/datasets/zavzyatiy/cars_from_drom.ru_archive_2007-2025/resolve/main/drom_archive_2007-2025_full_27-07-2025.csv
```

Индексы вынесены в отдельную миграцию и создаются после загрузки:

```bash
goose up-to 1
go run ./cmd/liquidrive import-archive
goose up
```

Загрузка идёт одной транзакцией: при ошибке в таблице остаётся прежнее содержимое. Если таблица не пуста, команда завершается с ошибкой, перезаливка делается флагом `-truncate`. Строки, которые не удалось разобрать, пишутся в `<файл>.rejects.csv` (флаг `-rejects`) и загрузку не прерывают.

После загрузки выполняется `VACUUM (ANALYZE)`: без заполненной visibility map index-only scan по покрывающему индексу читает кучу на каждую строку.

На Ryzen 7 5700X с NVMe 12,1 млн строк загружаются в таблицу без индексов за 2 мин 8 с вместе с `VACUUM`, индексы строятся ещё за 30 с.

## Схема `archive.drom_listing`

Одна строка на запись CSV, ключ `row_num` — номер записи в файле. `external_id` из URL объявления не уникален: одно объявление встречается в архиве дважды под разными моделями.

Из 58 колонок CSV 26 относятся к грузовикам и спецтехнике и во всём архиве пусты. Они не загружаются, а непустое значение в них отправляет строку в отказы. Остальные колонки приведены к типам: целые выгружены как `2009.0`, объём двигателя и мощность округлены до десятых, поле «Владелец» разделено на тип продавца и стаж на площадке, «Владельцы» хранятся числом, где 4 означает «4 и более».

Часть значений в исходном датасете достроили его авторы. Пропуски заполнены по ближайшей конфигурации, расхождения со справочником конфигураций исправлены. Эти сведения сохранены:

| Колонка | Содержание |
|---|---|
| `imputed` | колонки, заполненные авторами датасета |
| `corrected` | колонки, исправленные авторами датасета |
| `corrected_from` | исходные значения исправленных колонок; `NULL`, если их нельзя однозначно разделить (внутри комплектаций бывают запятые) |
| `no_reference_config` | модели нет в справочнике конфигураций датасета |

Дробная мощность почти всегда означает подставленное среднее. Для обучения и квантилей цены достроенные значения стоит исключать или помечать.

## Ноутбуки

```bash
cd ml
uv sync
uv run jupyter nbconvert --to notebook --execute --inplace notebooks/segment_selection.ipynb
```

`segment_selection.ipynb` ранжирует модели и поколения по числу объявлений за 2023–2025 и разбросу цен внутри однородных групп.

## Тесты

```bash
go test ./...
```
