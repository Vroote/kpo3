# ВышBuild

ДЗ №3 по конструированию программного обеспечения. Студент загружает исходники и сразу получает отчёт эвристической проверки. Преподаватель может открыть сводку по всем попыткам задания в браузере или получить её по API.

## Запуск

Откройте терминал в корне проекта при запущенном Docker Engine.

```bash
base_url="http://127.0.0.1:${VYSHBUILD_PORT:-8080}"
docker compose up --build -d
curl -fsS --retry 5 --retry-connrefused "$base_url/healthz"
```

Compose публикует Gateway на `127.0.0.1:8080`. Если порт занят, выполните `export VYSHBUILD_PORT=8081` перед запуском. Тома `artifacts` и `reports` сохраняются после `docker compose down`.

## Сдача и просмотр результатов

Команды используют `curl` и Python 3. Выполняйте их в том же терминале, где задан `base_url`.

```bash
demo_dir=$(mktemp -d)
assignment_id="demo-$(date +%s)"
printf 'int main() { return 0; }\n' > "$demo_dir/main.cpp"
printf 'cmake_minimum_required(VERSION 3.20)\nproject(Demo)\nadd_executable(demo main.cpp)\n' > "$demo_dir/CMakeLists.txt"
printf '# Моя работа\n' > "$demo_dir/README.md"
(cd "$demo_dir" && python3 -m zipfile -c project.zip main.cpp CMakeLists.txt)
(cd "$demo_dir" && python3 -m zipfile -c readme.zip README.md)

curl --fail-with-body -sS -w 'HTTP %{http_code}\n' -o "$demo_dir/passed.json" \
  -F 'student=Иван Петров' -F "assignment_id=$assignment_id" \
  -F "file=@$demo_dir/project.zip" "$base_url/submissions"
curl --fail-with-body -sS -w 'HTTP %{http_code}\n' -o "$demo_dir/failed.json" \
  -F 'student=Анна Иванова' -F "assignment_id=$assignment_id" \
  -F "file=@$demo_dir/readme.zip" "$base_url/submissions"

submission_id=$(python3 -c 'import json, sys; print(json.load(sys.stdin)["submission_id"])' < "$demo_dir/passed.json")
curl -fsS "$base_url/submissions/$submission_id/report"
curl -fsS "$base_url/assignments/$assignment_id/reports"
printf '%s\n' "$base_url/assignments/$assignment_id/view"
```

Обе загрузки возвращают HTTP 201. В сводке отчёт по `project.zip` содержит `status: passed`, а отчёт по `readme.zip` — `status: failed`. Последняя команда печатает адрес HTML-сводки. Для задания без отчётов API возвращает пустой массив `reports`.

Спецификацию Gateway можно импортировать в Postman для вызова локального API. Swagger Editor подходит для просмотра схем и операций. См. [OpenAPI](openapi.yaml).

## Архитектура

| Компонент | Ответственность | Данные |
|---|---|---|
| Gateway | Принимает multipart, проверяет метаданные, синхронно вызывает сервисы. Отдаёт JSON и HTML | Без постоянного состояния |
| Store | Регистрирует сдачу вместе с файлом и выдаёт их по идентификатору | Файлы, метаданные и копии подтверждённых отчётов в томе `artifacts` |
| Analyze | Получает артефакт из Store, применяет эвристику и сохраняет отчёт | Исходные JSON-отчёты в томе `reports` |

Идентификаторы `artifact_id` и `submission_id` совпадают, так как каждой сдаче соответствует один новый артефакт. При повторной загрузке Gateway получает новый идентификатор. В сводке видны все принятые попытки.

Порядок вызовов при сдаче.

1. Студент отправляет `POST /submissions` с `student`, `assignment_id` и `file`.
2. Gateway передаёт файл и метаданные в `POST /artifacts`. Store атомарно регистрирует сдачу и возвращает `artifact_id` до запуска анализа.
3. Gateway отправляет в `POST /reports` идентификатор, имя файла, имя студента, идентификатор задания и время сдачи. Analyze вызывает `GET /artifacts/{artifact_id}` у Store, проверяет файл и сохраняет JSON-отчёт.
4. Gateway сохраняет копию подтверждённого отчёта у записи в Store и возвращает результат. При чтении сводки Gateway объединяет записи Store и отчёты Analyze по ID. Из Analyze также доступны отчёты, созданные предыдущей версией.

[Схема архитектуры](docs/HW3/architecture.svg)

### Сбой сервиса

- При загрузке новой сдачи без доступа к Store Gateway возвращает HTTP 503 и пропускает анализ.
- Analyze недоступен. Gateway возвращает HTTP 503 с `artifact_id`. Сдача остаётся видна в JSON и HTML со статусом `pending`, а готовые результаты доступны из Store. У `pending` поля `checked_at` и `success` равны `null`.
- После запуска Analyze вызовите `POST /submissions/{submission_id}/retry`. Gateway использует сохранённый файл и исходные метаданные. Готовый отчёт возвращается по тому же ID, в том числе из Analyze при выключенном Store. Если Store недоступен и готового отчёта нет, повтор возвращает HTTP 503. В ошибке загрузки или повтора есть `artifact_id`, если Gateway успел подтвердить сохранение сдачи в ходе запроса.
- При недоступности одного сервиса сводка показывает доступные данные и включает `partial: true`. Таймаут внутреннего вызова, который мешает завершить запрос, даёт HTTP 504. По известному идентификатору можно прочитать состояние сдачи и повторить анализ.
- Неполный отчёт или сводка другого задания от Analyze дают HTTP 502 с `analyze_bad_response`. Если файл уже записан, ошибка содержит `artifact_id`.

Если `retry` уже получил готовый отчёт из Analyze, Gateway возвращает этот отчёт с HTTP 200 при таймауте записи копии в Store или ответе Store `500 store_error`. Копия дописывается при повторе после восстановления Store. До этого сводка при выключенном Analyze показывает `pending` с признаком неполных данных.

Отчёты из прежней версии читаются через Analyze. Файлы, оставшиеся в прежнем хранилище после сбоя без отчёта, нужно загрузить повторно для регистрации метаданных.

Gateway ждёт каждый внутренний HTTP-вызов до 8 секунд. Analyze ждёт чтение артефакта из Store до 4 секунд.

Ниже первый запрос вернёт 503 с `store_unavailable`. Второй вернёт 503 с `analyze_unavailable` и идентификатором сдачи. Пока Analyze выключен, сводка показывает `pending`. После запуска Analyze команда `retry` возвращает отчёт по тому же ID.

```bash
docker compose stop store
curl -sS -i -F 'student=Иван Петров' -F "assignment_id=$assignment_id" \
  -F "file=@$demo_dir/main.cpp" "$base_url/submissions"
docker compose start store

docker compose stop analyze
curl -sS -w 'HTTP %{http_code}\n' -o "$demo_dir/pending.json" \
  -F 'student=Ожидает проверки' -F "assignment_id=$assignment_id" \
  -F "file=@$demo_dir/main.cpp" "$base_url/submissions"
pending_id=$(python3 -c 'import json, sys; print(json.load(sys.stdin)["error"]["artifact_id"])' < "$demo_dir/pending.json")
curl -fsS "$base_url/submissions/$pending_id/report"
curl -fsS "$base_url/assignments/$assignment_id/reports"
docker compose start analyze
curl -fsS --retry 5 --retry-connrefused -X POST "$base_url/submissions/$pending_id/retry"
```

После пересоздания контейнеров отдельный отчёт и сводка сохраняются.

```bash
docker compose down
docker compose up -d
curl -fsS --retry 5 --retry-connrefused "$base_url/healthz"
curl -fsS "$base_url/submissions/$submission_id/report"
curl -fsS "$base_url/assignments/$assignment_id/reports"
```

## Эвристика

Для этого задания достаточно оценить структуру сдачи. Проверка размера и имён быстро выявляет пустые файлы и ZIP без исходника или манифеста сборки. Одни и те же правила применяются к нескольким языкам, а для чтения каталога ZIP достаточно стандартной библиотеки Go.

- Одиночный файл проходит проверку, если он непустой и имеет расширение `.c`, `.cc`, `.cpp`, `.go`, `.java`, `.py`, `.rs`, `.js` или `.ts`.
- ZIP проходит проверку при наличии непустого исходника и непустого манифеста сборки. Поддерживаются `CMakeLists.txt`, `Makefile`, `go.mod`, `pom.xml`, `build.gradle`, `pyproject.toml`, `Cargo.toml` и `package.json`. Эти файлы могут лежать во вложенных каталогах.
- Пустые файлы, нечитаемый каталог ZIP, неподдерживаемые форматы и ZIP только с README дают `failed` с объяснением. Лимиты составляют 10 МиБ на файл, 10 МиБ + 64 КиБ на multipart-запрос, 1000 записей в ZIP и 100 МиБ заявленного несжатого размера.

Проверка по каталогу ZIP читает имена, размеры и границы записей. Учитываются обычные незашифрованные файлы в форматах Store и Deflate. Эвристика работает без распаковки, проверки контрольных сумм и запуска присланного кода. Зелёный результат означает, что выполнены правила по структуре файлов.

## Проверки и роль ИИ

Сквозные тесты проверяют в том числе сохранение `pending` после перезапуска Store и повтор анализа по тому же ID. Регрессионные тесты подают Gateway некорректные ответы Analyze. Для запуска нужен Go 1.24 или новее.

```bash
go test -count=1 ./...
```

Я ставил задачи и сверял результаты по ходу работы. При ревью исходников и тестов я заметил, что сохранённая сдача пропадает из сводки при сбое Analyze. Предложил сохранять данные сдачи до анализа, показывать `pending` и повторять анализ по тому же ID. ИИ предложил начальную схему и эвристику, написал код и внёс исправления по замечаниям. Тесты писали отдельные агенты ИИ. Они проверили запуск в Docker, в том числе отказ записи в Store.

Ход работы, постановки задач и результаты проверок записал в [черновике отчёта](docs/HW3/Отчет_черновик.txt). Итоговая версия доступна в [PDF](docs/HW3/Отчет_чистовик.pdf).
