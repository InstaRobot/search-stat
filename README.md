# search-stat

**MCP-сервер для подбора тем и проверки поискового спроса.** Агент может сравнить
варианты заголовка, найти похожие запросы и посмотреть, растёт ли интерес к теме.
Сервер работает по запросу и возвращает данные по одной стране за вызов.

- **Яндекс Wordstat** даёт число запросов за 30 дней, историю по дням, неделям и месяцам, похожие фразы и распределение по регионам.
- **Google Trends RSS** показывает, что сейчас набирает популярность в выбранной стране. Лента доступна без ключа Google. Месячной частотности произвольной фразы в ней нет.

[Быстрый старт](#быстрый-старт) · [Dokploy](#deploy-with-dokploy) · [Google Trends](#подключение-google-trends) · [Wordstat](#подключение-яндекс-wordstat) · [Подключение агента](#подключение-mcp-к-агенту) · [Примеры](#примеры-использования) · [Развёртывание вручную](#развёртывание-на-сервере)

## Какой инструмент выбрать

| Задача | Инструмент MCP | Что смотреть в ответе |
| --- | --- | --- |
| Проверить источник и страну без платных запросов | `search_capabilities` | `capabilities`, `evidence`, `issues` |
| Найти свежие темы в Google | `google_trending_now` | `items` с заголовками, временем публикации и оценкой трафика |
| Сравнить формулировки или получить динамику | `keyword_metrics` | `rows[].count_30d` или `rows[].points` |
| Найти уточнения и похожие запросы | `keyword_ideas` | `items[].phrase`, `count_30d`, `origins` |
| Узнать, в каких регионах чаще ищут фразу | `keyword_regions` | `items` по регионам или городам |
| Отобрать популярные, растущие и сезонные темы | `topic_candidates` | `rankings`, `candidates`, `coverage`, `stop_reasons` |

**Для проверки заголовка** достаточно `keyword_metrics` с `match: "exact"`
и `window: "rolling_30d"`. Для поиска новой темы начните с ленты Google
или похожих запросов Яндекса. Четыре последних инструмента в таблице
используют платные методы Wordstat. [Как ограничить расходы](#как-ограничить-расходы).

## Быстрый старт

Для запуска через панель перейдите к [Deploy with Dokploy](#deploy-with-dokploy).
Там для первого запуска достаточно одного токена. Ниже описан локальный
вариант с файлами конфигурации и отдельными ключами агентов.

Для Linux или macOS понадобятся Git, Docker, OpenSSL, curl и jq. Выполняйте
команды от обычного пользователя с доступом к Docker. Сначала запустим
Google Trends для России (`RU`) и Сербии (`RS`). Wordstat пока выключен.

### 1. Соберите образ

```sh
git clone https://github.com/InstaRobot/search-stat.git
cd search-stat
docker build -t search-stat:local .
```

### 2. Создайте конфигурацию и ключ агента

Файлы хранятся вне репозитория. Если каталог `~/.search-stat` уже есть,
следующий блок остановится на `mkdir` и сохранит существующие настройки.

```sh
(
  set -eu
  umask 077
  mkdir "$HOME/.search-stat"
  openssl rand -hex 32 > "$HOME/.search-stat/author.key"
  cat > "$HOME/.search-stat/config.json" <<'JSON'
{
  "listen": "0.0.0.0:8080",
  "allowed_origins": [],
  "agents": [
    {"id": "author", "key_file": "author.key"}
  ],
  "wordstat": {"enabled": false},
  "google_trends_rss": {"enabled": true, "markets": ["RU", "RS"]}
}
JSON
)
```

`author.key` даёт доступ к MCP. Храните его как пароль. Для каждого нового агента
создайте отдельный файл и запись в `agents` с уникальным `id`. В каждом файле
ключа должна быть одна строка без префикса авторизации. Относительные пути
сервер отсчитывает от каталога `config.json`.

### 3. Запустите контейнер

```sh
docker run -d --name search-stat-local --read-only \
  --user "$(id -u):$(id -g)" \
  -p 127.0.0.1:8080:8080 \
  -v "$HOME/.search-stat:/run/search-stat:ro" \
  -e SEARCH_STAT_CONFIG=/run/search-stat/config.json \
  search-stat:local

curl -fsS --retry 5 --retry-connrefused http://127.0.0.1:8080/ready
curl -fsS http://127.0.0.1:8080/live
```

Ответы `ready` и `live` подтверждают запуск процесса. Эти маршруты не обращаются
к источникам. Порт доступен только с этой машины. Флаг `--user` позволяет
контейнеру читать закрытые файлы создавшего их пользователя.

### 4. Первый вызов MCP

Можно сразу подключить [Codex CLI](#codex-cli) или [Claude Code](#claude-code)
и попросить агента показать пять популярных тем в Сербии.

<details>
<summary>Проверить через curl и подготовить функцию search_stat_call для примеров ниже</summary>

Скопируйте блок целиком в Bash или Zsh. Функция `search_stat_call` останется
доступна в текущем терминале. Последняя команда запросит пять тем из Google.

```sh
search_stat_call() {
  local payload
  payload=$(jq -cn --arg name "$1" --argjson args "$2" '{
    jsonrpc: "2.0", id: 1, method: "tools/call",
    params: {name: $name, arguments: $args, _meta: {
      "io.modelcontextprotocol/protocolVersion": "2026-07-28",
      "io.modelcontextprotocol/clientInfo": {name: "readme", version: "1"},
      "io.modelcontextprotocol/clientCapabilities": {}
    }}
  }') || return 1
  printf 'Authorization: Bearer %s\n' "$(cat "$HOME/.search-stat/author.key")" |
    curl -fsS http://127.0.0.1:8080/mcp \
      -H @- -H 'Content-Type: application/json' \
      -H 'Accept: application/json, text/event-stream' \
      -H 'MCP-Protocol-Version: 2026-07-28' \
      -H 'Mcp-Method: tools/call' -H "Mcp-Name: $1" \
      --data "$payload" |
    jq '.result.structuredContent // .error'
}

search_stat_call google_trending_now '{"market":"RS","limit":5}'
```

При успехе вы увидите `status: "ok"`, `market: "RS"`, список `items` и
`usage.paid_calls: 0`. Если тем меньше пяти, сервер вернёт доступные.
Для проверки без интернета после сборки выключите оба источника
и используйте `tools/list` в MCP-клиенте.

</details>

## Подключение Google Trends

В быстром старте лента уже включена через `google_trends_rss.enabled: true`.
Сервер читает RSS со страницы
[«Популярные запросы» Google Trends](https://support.google.com/trends/answer/3076011?hl=ru).
Посмотреть исходные ленты можно для [России](https://trends.google.com/trending/rss?geo=RU)
и [Сербии](https://trends.google.com/trending/rss?geo=RS).

Чтобы добавить страну, укажите её двухбуквенный код в верхнем регистре.
В Dokploy обновите `MARKETS` и выполните Redeploy. При локальном запуске
обновите `google_trends_rss.markets` и выполните `docker restart search-stat-local`.
Код `market` выбирает страну, язык поисковой фразы задаёт сам автор.
Для проверки используйте [функцию из шага 4](#4-первый-вызов-mcp).

```sh
search_stat_call search_capabilities '{"market":"RU","sources":["google_trends_rss"]}'
```

При успешном чтении `evidence` будет равно `"rss"`. Поле `data_confirmed`
показывает, нашлись ли записи. В `google_trending_now` поле `approx_traffic`
содержит приблизительную оценку из ленты и может быть пустым. Используйте
её для отбора инфоповодов. Для сравнения частотности заголовков нужен Wordstat.

## Подключение Яндекс Wordstat

Сервер обращается к [методам Wordstat](https://aistudio.yandex.ru/ru/docs/search-api/concepts/wordstat)
через Yandex Search API. Для доступа понадобятся каталог в Yandex Cloud,
сервисный аккаунт и отдельный API-ключ.

### 1. Получите ключ

1. Выберите каталог, проверьте платёжный аккаунт и скопируйте идентификатор каталога (`folderId`).
2. Выдайте сервисному аккаунту роль `search-api.webSearch.user` в этом каталоге.
3. [Создайте API-ключ](https://aistudio.yandex.ru/ru/docs/ai-studio/operations/get-api-key)
   с областью действия `yc.search-api.execute`. Требования приведены в [примере Яндекса](https://aistudio.yandex.ru/ru/docs/search-api/operations/wordstat-gettop).
4. В [Dokploy](#deploy-with-dokploy) заполните `YANDEX_FOLDER_ID` и `YANDEX_API_KEY`.
   Для RU и RS шаги 2 и 3 ниже нужны только при ручной настройке регионов.
   Для файлового режима сохраните **секретную часть** ключа
   одной строкой в `~/.search-stat/wordstat.key`. Ограничьте права командой
   `chmod 600 "$HOME/.search-stat/wordstat.key"`. Сервер добавляет `Api-Key` сам.

Ключ Яндекса должен отличаться от всех ключей агентов. Храните его только
на стороне сервера. Агенту достаточно его собственного ключа MCP.

### 2. Найдите коды стран

Подставьте идентификатор каталога в первой строке. Метод
[GetRegionsTree](https://aistudio.yandex.ru/ru/docs/search-api/api-ref/Wordstat/getRegionsTree)
возвращает дерево регионов без списания за запрос. Команда выбирает узлы
России и Сербии на любом уровне вложенности.

```sh
FOLDER_ID='ЗАМЕНИТЕ_НА_ID_КАТАЛОГА'
printf 'Authorization: Api-Key %s\n' "$(cat "$HOME/.search-stat/wordstat.key")" |
  curl -fsS https://searchapi.api.cloud.yandex.net/v2/wordstat/getRegionsTree \
    -H @- -H 'Content-Type: application/json' \
    --data "$(jq -cn --arg id "$FOLDER_ID" '{folderId:$id}')" |
  jq '.. | objects | select(.label == "Россия" or .label == "Сербия") | {id,label}'
```

Если страна не нашлась, замените фильтр jq на `'.. | objects | select(.id and .label) | {id,label}'`
и проверьте названия в ответе. Добавляйте только найденные страны.
Нужны и `id`, и `label` с точным написанием из дерева.

### 3. Включите Wordstat

В `~/.search-stat/config.json` замените значение поля `wordstat` следующим
объектом. Заполните все строки в угловых скобках. Если нужна только одна
страна, удалите вторую запись из `markets`.

```json
{
  "enabled": true,
  "folder_id": "<идентификатор каталога>",
  "key_file": "wordstat.key",
  "markets": {
    "RU": {"id": "<id России>", "label": "<label России>"},
    "RS": {"id": "<id Сербии>", "label": "<label Сербии>"}
  }
}
```

Перезапустите контейнер и проверьте подключение [функцией из шага 4](#4-первый-вызов-mcp).
Замените `RU` на код настроенной страны, если выбрали другой рынок.

```sh
docker restart search-stat-local
curl -fsS --retry 5 --retry-connrefused http://127.0.0.1:8080/ready
search_stat_call search_capabilities '{"market":"RU","sources":["yandex_wordstat"]}'
```

При `market_supported: true` и `evidence: "tree"` сервер подтвердил регион.
Для Wordstat поле `data_confirmed` здесь остаётся `null`. Получить число
запросов можно отдельным платным вызовом `keyword_metrics`.

### Как ограничить расходы

| Метод Wordstat | Задача | Оценка сервера за одну отправку |
| --- | --- | ---: |
| `GetRegionsTree` | Проверка страны | 0 коп. |
| `GetTop` | Частотность за 30 дней или похожие фразы | 2 коп. |
| `GetDynamics` | История одной фразы | 2 коп. |
| `GetRegionsDistribution` | География одной фразы | 5 коп. |

Сервер оценивает расход в копейках по рублёвой модели. Сверьте её с разделом
**Wordstat** в [тарифах Яндекса](https://aistudio.yandex.ru/ru/docs/search-api/pricing).
Фактическое списание определяет провайдер.

**Лимиты действуют на один вызов инструмента.** Задавайте `budget_kopecks`
для ограничения оценки и `max_paid_calls` для ограничения числа платных отправок.
При нуле разрешены только бесплатные операции. Без этих параметров общего
лимита расходов нет. Каждый повтор начинает новый расчёт. У `search_capabilities`
и `google_trending_now` платных вызовов нет, оба параметра для них недопустимы.

## Подключение MCP к агенту

Подойдёт клиент **Streamable HTTP** с поддержкой заголовка `Authorization: Bearer <ключ агента>`.
Локальный адрес — `http://127.0.0.1:8080/mcp`. Если агент работает на другой машине,
укажите [HTTPS-адрес сервера](#развёртывание-на-сервере) и передайте ему только
его собственный секрет через защищённое хранилище.

### Codex CLI

Для локального примера запустите команды в терминале, из которого работаете с Codex.
Регистрацию через `codex mcp add` достаточно выполнить один раз.

```sh
export SEARCH_STAT_TOKEN="$(cat "$HOME/.search-stat/author.key")"
codex mcp add search-stat --url http://127.0.0.1:8080/mcp \
  --bearer-token-env-var SEARCH_STAT_TOKEN
codex mcp list
```

Запустите `codex` из этого же терминала. В новых сеансах задавайте
`SEARCH_STAT_TOKEN` до старта клиента. В [настройках Codex](https://developers.openai.com/codex/mcp)
сохраняется имя переменной, значение читается из окружения.

### Claude Code

В каталоге проекта, где работает агент, зарегистрируйте сервер с областью
`local`. Сохраните одинарные кавычки в команде — тогда в настройку попадёт
имя переменной. [Claude Code подставит её значение из окружения](https://code.claude.com/docs/en/mcp#environment-variable-expansion-in-mcpjson).

```sh
export SEARCH_STAT_TOKEN="$(cat "$HOME/.search-stat/author.key")"
claude mcp add --transport http --scope local search-stat http://127.0.0.1:8080/mcp \
  --header 'Authorization: Bearer ${SEARCH_STAT_TOKEN}'
claude mcp list
```

Запустите `claude` в этом же терминале и проверьте подключение в `/mcp`.
Для повторного запуска достаточно задать переменную окружения.
Если оба агента работают одновременно, выдайте второму собственный ключ
и измените путь в его команде `export`.

**Проверка для любого агента**

> Покажи инструменты search-stat. Вызови только google_trending_now для RS
> с limit 5. Верни таблицу с темой, временем публикации и оценкой трафика.
> В конце укажи usage.paid_calls.

Сервер объявляет все шесть инструментов даже при выключенных источниках.
Проверяйте доступность данных через `search_capabilities`.

## Примеры использования

### Выбрать заголовок для статьи

> Пишу статью об интернете в Турции. Что в России чаще искали за последние
> 30 дней — «интернет в турции» или «мобильный интернет в турции»?
> Сравни точную частотность. Покажи обе фразы, число запросов и выражения
> Wordstat. Если данных нет, так и напиши. Сделай один вызов `keyword_metrics`
> с `match: "exact"`, `budget_kopecks: 4` и `max_paid_calls: 2`.

В режиме `exact` сервер фиксирует число слов, порядок и словоформы. Передавайте
обычный текст без операторов. Если нужен более широкий охват, выберите `broad`.
Режим `phrase` фиксирует число слов, `raw` позволяет задать операторы вручную.

### Подобрать темы для блога

> Найди пять тем для блога об интернете в Турции. Аудитория — читатели
> из России. Раздели популярные и растущие запросы, предложи заголовки
> и укажи, сколько тем удалось проверить. Используй один вызов `topic_candidates`
> с параметрами ниже. Не повторяй его автоматически.

```json
{
  "market": "RU",
  "seeds": ["интернет в турции"],
  "include_google_trends": true,
  "trend_filter": {"language": "ru", "include": ["роуминг"], "exclude": ["вакансии"]},
  "max_depth": 1,
  "history_limit": 5,
  "result_limit": 5,
  "budget_kopecks": 20,
  "max_paid_calls": 10
}
```

При `include_google_trends: true` сервер отбирает подходящие темы ленты
и проверяет их через Wordstat. Здесь `trend_filter` дополнительно учитывает
темы о роуминге и исключает вакансии. Исключения имеют приоритет.
Словари словоформ есть для `ru` и `sr`.

### Найти похожие запросы, сравнить месяцы и посмотреть географию

Следующие команды используют [функцию из шага 4](#4-первый-вызов-mcp) и **платные методы
Wordstat**. Выполняйте только нужную команду. Суммарная оценка для трёх команд
с указанными лимитами — до 9 копеек.

```sh
# До десяти уточнений и ассоциаций
search_stat_call keyword_ideas '{
  "market":"RU", "seeds":["интернет в турции"], "limit":10,
  "budget_kopecks":2, "max_paid_calls":1
}'

# Динамика по завершённым месяцам
search_stat_call keyword_metrics '{
  "market":"RU", "phrases":["интернет в турции"], "match":"broad",
  "window":"history", "period":"month", "from":"2026-01-01", "to":"2026-06-30",
  "budget_kopecks":2, "max_paid_calls":1
}'

# Пять городов по одной фразе
search_stat_call keyword_regions '{
  "market":"RU", "phrase":"интернет в турции", "level":"cities", "limit":5,
  "budget_kopecks":5, "max_paid_calls":1
}'
```

В `history` обе даты включены. Укажите не более 10 000 завершённых периодов
UTC на фразу. Неделя длится с понедельника по воскресенье, месяц задаётся
с первого по последний день. Для недель и месяцев используйте `broad`
или `raw` с единственным допустимым оператором `+`. Не складывайте частоты
пересекающихся фраз или вложенных регионов.

## Примеры вызовов

Массив ниже содержит три независимых примера `params` для MCP `tools/call`.
Отправляйте по одному объекту. Первые два примера могут расходовать средства
Wordstat. Третий проверяет поведение при нулевом бюджете.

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

### Как читать ответ

MCP возвращает данные в `result.structuredContent`. Функция `search_stat_call`
выводит этот объект напрямую. Вот сокращённый ответ для первого примера
на тестовых данных.

```json
{
  "status": "ok",
  "market": "RU",
  "rows": [
    {
      "phrase": "мобильный интернет",
      "expression": "\"[!мобильный !интернет]\"",
      "count_30d": 810
    }
  ],
  "usage": {"paid_calls": 1, "estimated_kopecks": 2, "uncertain": false}
}
```

- **Точная частотность.** Из совпавшей строки Wordstat взято 810 запросов.
  Общий `totalCount` в тесте равен 1000. При разных числах в точных совпадениях
  сервер вернёт наибольшее и предупредит о `conflicting_count`.
- **Нет совпадения.** При `status: "partial"`, `reason: "no_exact_match"`
  и `count_30d: null` частотность неизвестна. Подставлять ноль нельзя.
  Платный запрос уже отправлен.
- **Подбор тем.** Во втором примере на исследование выделено до трёх
  платных запросов. Найдите для каждого ID из `rankings.popular` или
  `rankings.growing` запись с таким же `id` в `candidates`. Проверьте
  полноту данных по `coverage` и `stop_reasons`.
- **Нулевой бюджет.** При настроенном Wordstat третий вызов вернёт
  `status: "error"` и `issues[0].code: "budget_exhausted"` без обращения к Яндексу.

Полный список аргументов и полей ответа доступен в [схемах инструментов](internal/mcpserver/schemas.json)
и через `tools/list`.

## Deploy with Dokploy

Для одного агента достаточно создать **Application** и задать переменные
окружения. Сборку выполняет Dokploy, HTTPS обслуживает встроенный Traefik.
Можно начать с Google Trends и подключить Wordstat позже. Отдельные тома,
Docker Compose и база данных для этого варианта не нужны.

### 1. Подключите репозиторий

В проекте Dokploy создайте приложение `search-stat`. В разделе Settings
выберите [источник кода](https://docs.dokploy.com/docs/core/providers)
и [сборку из Dockerfile](https://docs.dokploy.com/docs/core/applications/build-type).

| Поле | Значение |
| --- | --- |
| Source | `Public Git URL` |
| Repository URL | `https://github.com/InstaRobot/search-stat.git` |
| Branch | `master` |
| Build Path | `/` |
| Build Type | `Dockerfile` |
| Docker File | `Dockerfile` |
| Docker Context Path | `.` |

Оставьте команду запуска из образа. Для ручного обновления отключите Auto Deploy.

### 2. Заполните Environment

Вставьте шаблон во вкладку [Environment](https://docs.dokploy.com/docs/core/applications)
и заполните `MCP_AUTH_TOKEN`. Сгенерируйте уникальный секрет, например командой
`openssl rand -hex 32`. Вставляйте только значение, без слова `Bearer`.
Оставьте обе строки `YANDEX_…` пустыми для первого запуска с Google Trends.

```dotenv
MCP_AUTH_TOKEN=
GOOGLE_TRENDS_ENABLED=true
MARKETS=RU,RS
YANDEX_FOLDER_ID=
YANDEX_API_KEY=
```

Храните секреты в переменных запущенного приложения. Не добавляйте их в Git,
Build Arguments или образ. Оставьте `Create .env file` выключенным. Ограничьте
доступ к настройкам Dokploy и Docker, где администраторы могут видеть значения.

**Не задавайте `SEARCH_STAT_CONFIG` в этом режиме.** Если переменная существует,
сервер использует только [файловую конфигурацию](#быстрый-старт). Пустой
или ошибочный путь останавливает запуск. Файловый режим подходит для нескольких
агентов с разными ключами и независимым отзывом доступа.

| Переменная | Что указать |
| --- | --- |
| `MCP_AUTH_TOKEN` | Обязательный секрет одного агента. Должен отличаться от ключа Яндекса. |
| `GOOGLE_TRENDS_ENABLED` | `true` по умолчанию. Укажите `false`, чтобы отключить RSS. |
| `MARKETS` | Общий список стран без повторов. По умолчанию `RU,RS`. |
| `YANDEX_FOLDER_ID` и `YANDEX_API_KEY` | Для Wordstat нужны оба значения. Укажите ID каталога и [секретную часть API-ключа](#1-получите-ключ) без префикса `Api-Key`. |
| `YANDEX_REGIONS` | Необязательная JSON-карта кодов и названий регионов Wordstat. Подробности ниже. |
| `MCP_ALLOWED_ORIGINS` | Если клиент передаёт `Origin`, перечислите разрешённые HTTPS-адреса через запятую, например `https://editor.example.org`. По умолчанию допускаются запросы без `Origin`. |

Для России и Сербии сервер берёт ожидаемые пары `225 / Россия` и `180 / Сербия`
из [справочника Яндекса](https://yandex.ru/dev/tasks-api/doc/ru/regions).
Перед платными вызовами он сверяет обе части с [деревом Wordstat](#2-найдите-коды-стран).
При несовпадении вернётся `unsupported_market`. Запрос на весь мир не отправляется.

Для других стран при включённом Wordstat добавьте код в `MARKETS` и задайте
`YANDEX_REGIONS` одной строкой. Например, для `MARKETS=RU,RS,DE` замените
заполнители в `{"DE":{"id":"<id из дерева>","label":"<название из дерева>"}}`.
Так же можно переопределить встроенные пары. Для Google Trends достаточно `MARKETS`.

### 3. Подключите домен и запустите приложение

1. Направьте DNS вашего поддомена на сервер Dokploy, например `stats.example.org`.
2. В [Networking → Domains](https://docs.dokploy.com/docs/core/domains) добавьте
   этот хост. Укажите **Path** `/mcp` и **Container Port** `8080`. Оставьте
   **Strip Path** выключенным и не добавляйте префикс через **Internal Path**.
3. Включите HTTPS и выберите Let's Encrypt. Не публикуйте порт `8080` в Ports.
   Сервер слушает `0.0.0.0:8080` внутри контейнера. Пути `/ready` и `/live`
   должны оставаться внутренними.
4. Сохраните настройки и нажмите **Deploy**. В Logs проверьте отсутствие
   `invalid_config`. Если оно появилось, поле `field` указывает на ошибочную настройку.

### 4. Проверьте доступ и подключите агента

Замените домен на свой. Запрос без ключа должен вернуть `401`.

```sh
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://stats.example.org/mcp
```

На машине агента передайте значение `MCP_AUTH_TOKEN` через менеджер секретов
в переменную `SEARCH_STAT_TOKEN`. Для Codex CLI зарегистрируйте сервер командой

```sh
codex mcp add search-stat --url https://stats.example.org/mcp \
  --bearer-token-env-var SEARCH_STAT_TOKEN
```

Для [Claude Code](#claude-code) укажите тот же HTTPS-адрес вместо локального.
Ключ Яндекса остаётся на сервере. Попросите агента показать шесть инструментов
и вызвать `google_trending_now` для `RS`. После подключения Яндекса проверьте
`search_capabilities` отдельно для `RU` и `RS` с `sources: ["yandex_wordstat"]`.
Эта проверка обращается только к дереву регионов.

**Обновление.** После изменения переменных сохраните их и выполните **Redeploy**.
Для сборки свежей версии из `master` нажмите **Deploy**. При смене токена
обновите секрет у агента и убедитесь, что старый ключ получает `401`.

## Развёртывание на сервере

Для ручного запуска на хосте без Dokploy используйте Docker и обратный прокси.

1. На хосте с Docker повторите [шаги 1–3](#быстрый-старт) под отдельным
   непривилегированным пользователем. Для автоматического запуска после
   перезагрузки добавьте `--restart unless-stopped` в `docker run` перед именем образа.
   Оставьте привязку порта к `127.0.0.1`.
2. Разрешите исходящие HTTPS-запросы к `trends.google.com` и, если включён Wordstat,
   к `searchapi.api.cloud.yandex.net`. Образ не требует базы данных или
   записи на диск. По умолчанию процесс использует UID/GID `65532:65532`.
   Если убираете `--user`, дайте этому пользователю чтение файлов и доступ к каталогу.
3. Настройте HTTPS на обратном прокси. Публикуйте только `POST /mcp`.
   Сохраняйте заголовки авторизации и MCP, отключите запись секретов и тел запросов
   в журналы. Оставьте на ответ сервера больше 60 секунд.
4. Укажите в клиенте адрес вида `https://stats.example.org/mcp`. Проверьте
   `tools/list` и `search_capabilities` с машины агента. Запрос без ключа
   к `POST /mcp` должен вернуть HTTP 401.

<details>
<summary>Пример Caddyfile для прокси на том же хосте</summary>

Замените `stats.example.org` на свой домен, направьте его DNS на сервер
и проверьте [условия автоматического HTTPS](https://caddyserver.com/docs/automatic-https).
[Правила Caddy](https://caddyserver.com/docs/caddyfile/directives/handle)
оставляют `/live` и `/ready` доступными только локально.

```caddyfile
stats.example.org {
    @mcp {
        method POST
        path /mcp
    }
    handle @mcp {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        respond 404
    }
}
```

</details>

**Доступ.** Пустой `allowed_origins` допускает клиентов без заголовка `Origin`.
Если клиент его передаёт, добавьте точное значение, например
`"https://editor.example.org"`, в этот массив. Настройки читаются при старте.

**Отзыв ключа.** Удалите запись из `agents`, оставив хотя бы одного действующего
агента, или замените файл ключа. Выполните `docker restart search-stat-local`,
дождитесь `ready` и проверьте `tools/list`. Старый ключ должен вернуть 401, новый — 200.
Удалите отозванный секрет из хранилища.

**Обновление.** Соберите новую версию с отдельным тегом. Сохраните старый
тег для отката. Остановите и удалите контейнер командами `docker stop search-stat-local`
и `docker rm search-stat-local`, затем повторите `docker run` с новым тегом.
Конфигурация и ключи останутся на хосте. Проверьте `/ready` и вызов инструмента.

<details>
<summary>Заголовки, версии протокола MCP и отмена запросов</summary>

Каждый запрос передаёт `Authorization: Bearer <ключ агента>`,
`Content-Type: application/json` и `Accept: application/json, text/event-stream`.

- **2025-11-25**. Выполните `initialize` с protocolVersion, clientInfo и capabilities,
  затем `notifications/initialized`. Дальше передавайте согласованную версию
  в `MCP-Protocol-Version`. Постоянная сессия не требуется.
- **2026-07-28**. Можно сразу вызвать инструмент. В каждом запросе передавайте
  `MCP-Protocol-Version: 2026-07-28`, `Mcp-Method: tools/call` и `Mcp-Name`
  с именем инструмента. Для `tools/list` измените Mcp-Method и опустите Mcp-Name.
  В `params` добавьте `_meta` с полями `io.modelcontextprotocol/protocolVersion`,
  `io.modelcontextprotocol/clientInfo` и `io.modelcontextprotocol/clientCapabilities`.
  См. [полный пример тела](docs/plans/20261229-search-stat.md#technical-details).

Для отмены отправьте `notifications/cancelled` с тем же ключом агента.
В `params.requestId` передайте исходный ID с сохранением типа. Число `1`
и строка `"1"` различаются. Используйте разные ID для одновременных вызовов
одного агента. Если одному ID соответствуют несколько активных вызовов,
сервер оставит их в работе. Уже отправленные запросы могут тарифицироваться.

</details>

## Диагностика

| Симптом | Что проверить |
| --- | --- |
| Контейнер завершился с `invalid_config` | Откройте Logs в Dokploy или выполните `docker logs search-stat-local`. Поле `field` указывает настройку. В режиме переменных удалите `SEARCH_STAT_CONFIG` целиком. В файловом режиме проверьте абсолютный путь, JSON и права чтения. |
| HTTP 401 или 403 | Для 401 проверьте ключ агента и передачу `Authorization` через прокси. Для 403 сверьте `Origin` с `MCP_ALLOWED_ORIGINS` или `allowed_origins`. |
| HTTP 413 или 429 | Уменьшите тело запроса или число одновременных вызовов. |
| `not_configured` или `unsupported_market` | Проверьте `enabled` и `markets` выбранного источника. Для Wordstat сверьте пару `id` и `label` с деревом регионов. |
| `provider_denied` | Проверьте каталог, роль, область действия и срок ключа Яндекса. Начните с `search_capabilities`. |
| `partial` или `usage.uncertain: true` | Изучите `issues`, `usage.paid_calls`, `estimated_kopecks` и `remaining_kopecks`. При неопределённом расходе перед повтором сверьте списание у провайдера. |

<details>
<summary>Лимиты сервера и ошибка response_limit</summary>

Процесс обслуживает до 16 вызовов MCP одновременно, до 4 обращений к Wordstat
и до 2 к RSS. При полной загрузке можно отправить отмену. На вызов MCP отведено
60 секунд, на запрос к источнику — 8 секунд. Тело запроса MCP ограничено
256 КиБ. Для метрик можно передать от 1 до 100 фраз длиной до 400 символов
каждая с учётом операторов.

При `response_limit` проверьте поле `issues[].source`.

- `service` означает ограничение массива в схеме или лимит результата MCP
  в 4 МиБ с учётом текстовой и структурированной копий. Сервер убирает
  целые строки с конца. Если первая строка не помещается, вернётся `error`.
  Сократите список фраз или число периодов.
- `yandex_wordstat` или `google_trends_rss` означает превышение 8 МиБ после
  распаковки ответа поставщика. Сервер отбрасывает его целиком. Проверьте
  `usage` перед повтором, так как платная отправка уже могла состояться.

</details>

## Локальные проверки

Для разработки нужны Go 1.27.5, C-компилятор для проверки гонок, Make, Git,
Docker, Python 3 и curl. Первая сборка может загрузить зависимости и базовый образ.

```sh
go test -count=1 -v -run '^TestREADME$' ./tests/integration
make check
git diff --check
sh scripts/coverage.sh
sh scripts/container-smoke.sh
sh scripts/release-check.sh
```

`TestREADME` читает [примеры вызовов](#примеры-вызовов) и проверяет четыре
сценария через локальный TLS-сервер с подменой ответов поставщиков. Порог покрытия
внутренних пакетов — 80%. Контейнерный тест проверяет оба режима запуска
без запросов к провайдерам.

**Статус проверки.** 30 декабря 2026 года обе реальные ленты Google Trends
для RU и RS ответили через локальный MCP-сервер в Docker. Частотность Wordstat
на этих рынках и удалённое подключение через HTTPS ещё предстоит проверить.
`release-check.sh` работает на тестовых данных и выводит `release=blocked`
до [приёмки на реальных источниках](docs/acceptance.md).
