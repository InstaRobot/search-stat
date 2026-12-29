# search-stat

MCP-сервер помогает выбрать тему статьи и проверить формулировку заголовка.
Яндекс Wordstat даёт частотность и историю. Google Trends RSS показывает текущие
всплески интереса по стране. По ленте нельзя определить месячную частоту фразы.

## Быстрая проверка без ключей

Из корня проекта с Go 1.27.5 и загруженными зависимостями выполните

```sh
go test -count=1 -v -run '^TestREADME$' ./tests/integration
```

Тест читает примеры ниже, запускает локальный TLS-сервер и подменяет ответы
поставщиков. Четыре сценария должны пройти без внешних запросов статистики.
Все числа в ответах вымышлены.

## Примеры вызовов

Каждый элемент массива — отдельные параметры `tools/call`. Выберите один
объект для одного вызова. При работе с реальным Wordstat первые два примера
могут привести к расходам.

```json
[
  {
    "name": "keyword_metrics",
    "arguments": {
      "market": "RU", "phrases": ["мобильный интернет"],
      "window": "rolling_30d", "match": "exact", "budget_kopecks": 2
    }
  },
  {
    "name": "topic_candidates",
    "arguments": {
      "market": "RU", "seeds": ["интернет в турции"],
      "max_depth": 1, "history_limit": 2, "result_limit": 2,
      "include_google_trends": false, "budget_kopecks": 6, "max_paid_calls": 3
    }
  },
  {
    "name": "keyword_metrics",
    "arguments": {
      "market": "RU", "phrases": ["мобильный интернет"],
      "window": "rolling_30d", "match": "exact", "budget_kopecks": 0
    }
  }
]
```

Читайте `result.structuredContent` в ответе JSON-RPC.

- **exact**. Для первого запроса `rows[0].expression` равно `"[!мобильный !интернет]"`.
  В совпавшей строке Wordstat `results[].count` равно 810. Именно это число попадает
  в `count_30d`, хотя общий `totalCount` равен 1000.
- **missing**. Если на тот же запрос пришли только другие фразы, получите
  `status=partial`, `reason=no_exact_match` и `count_30d=null`. Частота неизвестна.
  В обоих случаях оценка расхода составляет 2 копейки.
- **topics**. Во втором ответе смотрите `candidates`, рейтинги и `coverage`.
  На подбор отведено до трёх платных обращений и до 6 копеек.
- **zero**. Третий запрос вернёт `status=error` и `issues[0].code=budget_exhausted`.
  Даже дерево регионов не запрашивается.

Для месячной истории используйте `broad`. Для уточнения слов служит `keyword_ideas`,
для регионов — `keyword_regions`, для свежих тем — `google_trending_now`.
Доступность рынка проверяет `search_capabilities`. Страну задаёт `market`
(например, RU или RS), язык фразы её не определяет.
См. [схемы шести инструментов](docs/discovery/2026-12-29-search-stat/contracts/tools.json).

## Локальный запуск Docker

Подготовьте вне репозитория каталог `$HOME/.search-stat` с файлами
`config.json`, `author.key` и `editor.key`. В каждом файле ключа должна быть
одна строка с отдельным случайным секретом клиента без префикса Bearer.
Передайте ключи через хранилище секретов. Дайте процессу UID/GID 65532:65532
доступ на чтение файлов и проход по каталогу. Не открывайте чтение всем.
Относительные пути к ключам считаются от каталога конфигурации.

Для проверки запуска без обращений к поставщикам сохраните в `config.json`

```json
{
  "listen": "0.0.0.0:8080",
  "allowed_origins": [],
  "agents": [
    {"id": "author", "key_file": "author.key"},
    {"id": "editor", "key_file": "editor.key"}
  ],
  "wordstat": {"enabled": false},
  "google_trends_rss": {"enabled": false, "markets": ["RU", "RS"]}
}
```

Из корня репозитория соберите образ и запустите его на свободном локальном порту.

```sh
docker build -t search-stat:local .
docker run -d --name search-stat-local -p 127.0.0.1:8080:8080 \
  -v "$HOME/.search-stat:/run/search-stat:ro" \
  -e SEARCH_STAT_CONFIG=/run/search-stat/config.json search-stat:local
curl -fsS --retry 5 --retry-connrefused http://127.0.0.1:8080/ready
curl -fsS http://127.0.0.1:8080/live
```

Ожидаются `ready` и `live`. Эти маршруты проверяют процесс без проверки поставщиков.
С отключёнными источниками можно выполнить `tools/list`. Для остановки и удаления
этого контейнера выполните `docker stop search-stat-local`, затем
`docker rm search-stat-local`.

Только после разрешения на реальные пробы включите нужные источники через
`enabled=true`. Для RSS достаточно списка стран. Для Wordstat укажите
`folder_id`, `key_file` с именем отдельного файла ключа Яндекса и `markets`
вида `{"RU":{"id":"<код из дерева>","label":"<название из дерева>"}}`.
Замените заполнители проверенными строками и добавьте RS со своими значениями.
Ключ Яндекса остаётся на сервере. Секреты не должны попадать в образ, аргументы
инструментов, журналы или Git.

## Подключение MCP и отзыв доступа

Локальный адрес — `http://127.0.0.1:8080/mcp`. Для удалённого доступа нужен
HTTPS на доверенном прокси. Разрешите снаружи только `POST /mcp`.
Клиент Streamable HTTP должен передавать на каждый запрос
`Authorization: Bearer <ключ клиента>`, `Content-Type: application/json`
и `Accept: application/json, text/event-stream`. Если клиент отправляет Origin,
добавьте его точное значение вида `https://editor.example.org` в `allowed_origins`.
Пустой список допускает запросы без Origin.

- **2025-11-25**. Выполните `initialize` с protocolVersion, clientInfo и capabilities,
  затем `notifications/initialized`. Дальше передавайте согласованную версию
  в `MCP-Protocol-Version`. Постоянная сессия не требуется.
- **2026-07-28**. Можно сразу вызвать инструмент. В каждом запросе передавайте
  `MCP-Protocol-Version: 2026-07-28`, `Mcp-Method: tools/call` и `Mcp-Name`
  с именем инструмента. Для `tools/list` измените Mcp-Method и опустите Mcp-Name.
  В `params` добавьте `_meta` с полями `io.modelcontextprotocol/protocolVersion`,
  `io.modelcontextprotocol/clientInfo` и `io.modelcontextprotocol/clientCapabilities`.
  См. [полный пример тела](docs/plans/20261229-search-stat.md#technical-details).

Для отзыва удалите запись клиента из `agents`, оставив хотя бы один действующий
ключ. При замене выдайте новый секрет и смените файл ключа. Настройки читаются
при старте. Выполните `docker restart search-stat-local`, дождитесь `ready`
и проверьте `tools/list` с обоими ключами. Ожидаются 401 для старого и 200
для действующего. Затем удалите отозванный секрет из хранилища.

## Лимиты и диагностика

- На один вызов задавайте `budget_kopecks` и `max_paid_calls`. Они независимы.
  Без них общего денежного предела нет. По расчётной модели топ и динамика
  стоят по 2 копейки, распределение — 5, дерево и RSS бесплатны.
  Смотрите `usage.paid_calls`, `estimated_kopecks`, `remaining_kopecks` и `uncertain`.
  При неопределённом расходе сначала сверьте списание. Повтор создаёт новый бюджет.
- На процесс приходится до 16 одновременных запросов MCP, 4 к Wordstat и 2 к RSS.
  Предел тела запроса MCP — 256 КиБ, срок выполнения — 60 секунд, тайм-аут
  обращения к поставщику — 8 секунд. Для метрик допустимо 1–100 фраз,
  до 400 символов с операторами на выражение.
- При `invalid_config` проверьте путь SEARCH_STAT_CONFIG, JSON, уникальность
  клиентов и права на файлы. Для просмотра JSON-журнала используйте
  `docker logs search-stat-local`. При 401 проверьте Bearer, при 403 — Origin,
  при 413 уменьшите тело, при 429 снизьте параллелизм.
- При `partial` проверьте `issues`, `stop_reasons` и охват исследования.
  Для `provider_denied` сверьте каталог и права, для `unsupported_market` —
  конфигурацию страны и дерево. Не повторяйте платный запрос для диагностики.

## Проверки и выпуск

Нужны Go 1.27.5, C-компилятор для проверки гонок, make, Git, Docker,
Python 3 и curl. Первая сборка может потребовать загрузки зависимостей и базового образа.

```sh
make check
git diff --check
sh scripts/coverage.sh
sh scripts/container-smoke.sh
sh scripts/release-check.sh
```

Порог покрытия внутренних пакетов — 80%. Контейнер проверяется с отключёнными
источниками. Успех локальных тестов оставляет `release=blocked`.
Реальные пробы RU и RS и проверка удалённого доступа ещё не выполнены.
Порядок согласования и условия публикации указаны в [протоколе приёмки](docs/acceptance.md).
