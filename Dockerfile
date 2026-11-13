# Образ liquidrive. Собирается в два этапа: в первом есть Go и исходники,
# во второй попадает только готовый бинарь.

FROM golang:1.27.3 AS build
# Откуда качать модули. Подменить их зеркало не может: каждый модуль сверяется с хэшем в go.sum.
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src
# Зависимости — отдельным слоем: пока go.mod и go.sum не менялись, Docker берёт слой из кэша.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO_ENABLED=0 — статический бинарь, которому не нужна libc. Кэш компиляции Go
# хранится между сборками, поэтому пересборка после правки кода быстрая.
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/liquidrive ./cmd/liquidrive

# distroless/static: сертификаты, часовые пояса и пользователь nonroot. Оболочки
# и пакетного менеджера нет — в контейнере нечего запускать, кроме бинаря.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/liquidrive /usr/local/bin/liquidrive
ENTRYPOINT ["/usr/local/bin/liquidrive"]
