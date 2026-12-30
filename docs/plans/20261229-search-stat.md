# Plan: search-stat

## Overview

Реализовать один удалённый MCP-сервер для выбора тем и проверки формулировок статьи.
Частотность и история относятся к Яндексу. Google Trends RSS даёт текущие темы по стране.
Выпустить локально проверяемый переносимый Docker-образ с конфигурацией при запуске.
Результат разработки — кандидат на ручную приёмку RU и RS.

## Context (from discovery)

- Основание — [краткое описание](../discovery/2026-12-29-search-stat/00-summary.md), [ТЗ](../discovery/2026-12-29-search-stat/02-tech-spec.md), [архитектура](../discovery/2026-12-29-search-stat/03-architecture.md).
- Каталог из корня — `docs/discovery/2026-12-29-search-stat/`. Перед задачей читать её FR и указанную секцию.
- [Стек](../discovery/2026-12-29-search-stat/04-tech-stack.md) и [места файлов](../discovery/2026-12-29-search-stat/07-project-structure.md). Все пути Files отсчитываются от корня.
- [Модель](../discovery/2026-12-29-search-stat/05-data-model.md), [API](../discovery/2026-12-29-search-stat/06-api-contracts.md), [схемы](../discovery/2026-12-29-search-stat/contracts/tools.json) и [векторы](../discovery/2026-12-29-search-stat/contracts/examples.json) нормативны для реализации.
- [Граф задач](../discovery/2026-12-29-search-stat/13-tickets.json) содержит 26 требований с двумя критериями на каждое. Общая оценка 105 часов.
- Исключены Search Console, Google Ads, сторонние данные, интерфейс сайта, отдельная БД, межзапросный кэш и мониторинг тем по расписанию.

## Development Approach

- **Testing approach**: TDD — test first, implement, pass
- Идти по одному шагу в порядке плана. До кода написать или изменить проверки. Убедиться в ожидаемом падении, реализовать минимальный объём, повторить и упростить.
- В первом шаге допустимо завести пустой модуль перед тестом. Запуск общего контроля обязателен в конце каждого шага. Отмечать только проверенные пункты.
- При необходимости менять объём синхронно исправлять FR, критерии, контракт, тикеты и план. Продуктовые изменения согласовать с владельцем.
- Брать заготовки из [00-bootstrap](../discovery/2026-12-29-search-stat/00-bootstrap/README.md) выборочно. Не затирать рабочую конфигурацию. Не создавать и не запускать GitHub Actions.
- Изолировать сборки, фиксировать исходные каталоги, очищать только свои временные файлы. Не использовать настоящие ключи и внешние запросы статистики. Без публикации и деплоя.

## Testing Strategy

Следовать [стратегии](../discovery/2026-12-29-search-stat/22-test-strategy.md) и [регламенту](../discovery/2026-12-29-search-stat/12-dev-runbook.md). Go testing, httptest, управляемые часы, проверка гонок, два клиента на локальном TLS.
С T-124 добиваться покрытия внутренних пакетов не менее 80% и проходить `sh scripts/coverage.sh`.
С T-125 проверять образ через `sh scripts/container-smoke.sh`, с T-126 запускать `sh scripts/release-check.sh`. Во всех случаях без сети поставщиков.
Локальный отказ внешней зависимости не даёт права отмечать проверку успешной.

## Validation Commands

- `make check`
- `git diff --check`

## Implementation Steps

### Task 1: Модуль и локальные проверки

**Files:** `go.mod`, `go.sum`, `Makefile`, `internal/buildinfo/version.go`, `internal/buildinfo/version_test.go`

**Depends on:** нет

FR-001 · E1 · 3 ч · [12-dev-runbook.md §1](../discovery/2026-12-29-search-stat/12-dev-runbook.md). Взять go.mod.example и Makefile из 00-bootstrap. Проверку испорченного форматирования проводить на временной копии без рекурсивного вызова make check. До реальной зависимости go.sum не создавать.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/buildinfo` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Начать с теста версии сервера. Перенести шаблоны модуля и Makefile, реализовать Version, закрепить минимальную версию Go. Зависимость SDK и go.sum окончательно закрепить при первом импорте. (source: T-101)
- [x] Verify: AC-001-1: Given чистый checkout с Go 1.27.5. When запускается make check. Then проверены формат, vet, тесты, версия сервера 0.1.0. (test: internal/buildinfo/version_test.go)
- [x] Verify: AC-001-2: Given формат файла нарушен. When выполнен сценарий «Модуль и локальные проверки». Then цель check завершается ненулевым кодом. (test: internal/buildinfo/version_test.go)
- [x] Повторить `go test -count=1 ./internal/buildinfo` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 2: Настройки без секретов в образе

**Files:** `internal/config/config.go`, `internal/config/config_test.go`

**Depends on:** T-101

FR-002 · E1 · 3 ч · [12-dev-runbook.md §3](../discovery/2026-12-29-search-stat/12-dev-runbook.md). Правила в §3 регламента. Прочитать относительные пути от каталога JSON. Тестировать пустой ключ, пропущенный файл, неизвестное поле и отключённые источники.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/config` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Разобрать конфигурацию, файлы отдельных ключей, origin и соответствий стран. Отключённый источник имеет явный статус. В ошибках показывать только имена полей. (source: T-102)
- [x] Verify: AC-002-1: Given два разных ключа и разрешённые рынки. When загружена конфигурация. Then создано две записи доступа и задано множество рынков. (test: internal/config/config_test.go)
- [x] Verify: AC-002-2: Given ключ пуст, повторяется или Wordstat включён без API-ключа. When выполнен сценарий «Настройки без секретов в образе». Then старт остановлен до открытия порта без печати значений. (test: internal/config/config_test.go)
- [x] Повторить `go test -count=1 ./internal/config` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 3: Модель одного вызова

**Files:** `internal/model/model.go`, `internal/model/model_test.go`

**Depends on:** T-101

FR-003 · E1 · 3 ч · [05-data-model.md §2](../discovery/2026-12-29-search-stat/05-data-model.md). Нормализовать только регистр и пробелы. Различать алфавиты, счётчик 0 и nil. Сохранить родителя и категорию даже при дубле.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/model` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Задать типы, статусы, указатели для отсутствующих чисел, ключи сравнения и единую модель ошибок. Разделить основное написание и ключ сравнения. (source: T-103)
- [x] Verify: AC-003-1: Given равные фразы от двух источников. When совпадают рынок, период, режим и устройство. Then один кандидат сохраняет оба основания. (test: internal/model/model_test.go)
- [x] Verify: AC-003-2: Given регистр совпал, но изменился рынок, алфавит или оператор. When выполнен сценарий «Модель одного вызова». Then запросы остаются раздельными. (test: internal/model/model_test.go)
- [x] Повторить `go test -count=1 ./internal/model` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 4: Ограничение расходов агентом

**Files:** `internal/budget/ledger.go`, `internal/budget/ledger_test.go`

**Depends on:** T-103

FR-004 · E1 · 4 ч · [02-tech-spec.md §3.2](../discovery/2026-12-29-search-stat/02-tech-spec.md). Проверить нулевой бюджет, лимит методов, отмену до отправки, неизвестное списание и исчерпание ровно на последнем вызове.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/budget` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Реализовать резервирование до вызова и сверку после ответа в целых копейках. Отделить бюджет от технических ограничений и результата. (source: T-104)
- [x] Verify: AC-004-1: Given агент задал 6 копеек, потрачено 4 и зарезервировано 2. When нужен ещё один GetTop. Then новый вызов не стартует, причина budget_exhausted. (test: internal/budget/ledger_test.go)
- [x] Verify: AC-004-2: Given бюджет отсутствует. When выполнен сценарий «Ограничение расходов агентом». Then произвольный денежный предел не добавляется. (test: internal/budget/ledger_test.go)
- [x] Повторить `go test -count=1 ./internal/budget` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 5: Транспорт исходящих запросов

**Files:** `internal/provider/http.go`, `internal/provider/http_test.go`

**Depends on:** T-102, T-104

FR-005 · E1 · 4 ч · [03-architecture.md §4.4](../discovery/2026-12-29-search-stat/03-architecture.md). Только два фиксированных адреса поставщиков. 8 с на ответ и 8 МиБ после распаковки. Отделить заголовки, не повторять POST.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/provider` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Ввести раздельные клиенты HTTPS, общий ограничитель темпа Wordstat, отмену, пределы тела и разбор ошибок. Не повторять оплачиваемые вызовы автоматически. (source: T-105)
- [x] Verify: AC-005-1: Given два агента работают одновременно. When запущены запросы Wordstat. Then между стартами минимум 100 мс на весь процесс. (test: internal/provider/http_test.go)
- [x] Verify: AC-005-2: Given поставщик ответил 429, предложил редирект или истёк срок. When выполнен сценарий «Транспорт исходящих запросов». Then нет повторного списания и перехода, причина различима. (test: internal/provider/http_test.go)
- [x] Повторить `go test -count=1 ./internal/provider` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 6: Поддержка рынков

**Files:** `internal/wordstat/tree.go`, `internal/wordstat/tree_test.go`, `internal/wordstat/testdata/tree.json`

**Depends on:** T-105

FR-006 · E2 · 4 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Сверить id и label, хранить множество потомков в текущем вызове. Запретить незаметную подстановку мировой статистики.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/wordstat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Подготовить рекурсивное чтение GetRegionsTree и сверку с конфигурацией стран. Повторно использовать дерево только внутри вызова. (source: T-106)
- [x] Verify: AC-006-1: Given дерево содержит страну и дочерний город. When для рынка выбран настроенный идентификатор. Then набор потомков найден и в запрос уходит ID страны. (test: internal/wordstat/tree_test.go)
- [x] Verify: AC-006-2: Given идентификатор RS отсутствует. When выполнен сценарий «Поддержка рынков». Then unsupported_market без запроса по всему миру. (test: internal/wordstat/tree_test.go)
- [x] Повторить `go test -count=1 ./internal/wordstat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 7: Варианты сопоставления

**Files:** `internal/wordstat/match.go`, `internal/wordstat/match_test.go`

**Depends on:** T-103

FR-007 · E2 · 4 ч · [02-tech-spec.md §4.2](../discovery/2026-12-29-search-stat/02-tech-spec.md). Сравнить broad, phrase, exact и raw. Длину проверять после добавления операторов. Недельный или месячный ряд не должен ослаблять ограничения ввода.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/wordstat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Реализовать режимы broad, phrase, exact и raw, проверку длины после формирования и матрицу операторов по периодам. (source: T-107)
- [x] Verify: AC-007-1: Given введено «мобильный интернет». When выбран exact. Then получено выражение со всеми тремя ограничениями из контракта. (test: internal/wordstat/match_test.go)
- [x] Verify: AC-007-2: Given выбрана месячная история с кавычками. When выполнен сценарий «Варианты сопоставления». Then unsupported_match до платного обращения. (test: internal/wordstat/match_test.go)
- [x] Повторить `go test -count=1 ./internal/wordstat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 8: Топ и ассоциации

**Files:** `internal/wordstat/top.go`, `internal/wordstat/top_test.go`, `internal/wordstat/testdata/top.json`

**Depends on:** T-106, T-107

FR-008 · E2 · 4 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Проверить numPhrases как строку и не складывать results с associations. Закрыть случай расхождения числа при нескольких основаниях.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/wordstat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Отправлять один POST на уникальную исходную фразу. Различать общий охват, results и associations, сохранять происхождение и строковые int64. (source: T-108)
- [x] Verify: AC-008-1: Given топ и ассоциации содержат одну фразу с разными основаниями. When строится набор идей. Then обе ссылки на источник сохранены, числа не складываются. (test: internal/wordstat/top_test.go)
- [x] Verify: AC-008-2: Given count отрицателен или некорректен. When выполнен сценарий «Топ и ассоциации». Then invalid_provider_data вместо нуля. (test: internal/wordstat/top_test.go)
- [x] Повторить `go test -count=1 ./internal/wordstat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 9: Быстрая проверка для статьи

**Files:** `internal/service/metrics.go`, `internal/service/metrics_test.go`

**Depends on:** T-108

FR-009 · E2 · 4 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Сопоставить всю нормализованную строку results. Пропуск точного совпадения даёт null. Никаких вызовов истории и RSS.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/service` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Для rolling_30d использовать только GetTop и дерево. Проверять строку результата для exact, возвращать выражение, статус и дату. Не выполнять расширение. (source: T-109)
- [x] Verify: AC-009-1: Given три уникальные фразы и один повтор. When выполнен один вызов keyword_metrics. Then три GetTop, ноль GetDynamics и RSS, расчёт 6 копеек. (test: internal/service/metrics_test.go)
- [x] Verify: AC-009-2: Given есть только перестановка или вложенная фраза. When выполнен сценарий «Быстрая проверка для статьи». Then no_exact_match, count=null без подмены totalCount. (test: internal/service/metrics_test.go)
- [x] Повторить `go test -count=1 ./internal/service` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 10: История Wordstat

**Files:** `internal/wordstat/dynamics.go`, `internal/wordstat/dynamics_test.go`, `internal/service/metrics.go`, `internal/wordstat/testdata/history.json`

**Depends on:** T-106, T-107, T-109

FR-010 · E2 · 5 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Проверить границы UTC, полные недели и месяцы. Привязать отсутствующие даты к null, сохранить нули.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/wordstat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Добавить GetDynamics, календарные границы, сортировку, обнаружение дубликатов и пропусков. Проводить ветку history через keyword_metrics. (source: T-110)
- [x] Verify: AC-010-1: Given share приходит числом или строкой 0.002. When запрошен полный месяц. Then в обоих вариантах возвращена доля 0.002, нулевой count сохранён. (test: internal/wordstat/dynamics_test.go)
- [x] Verify: AC-010-2: Given нет октября или два разных значения на одну дату. When выполнен сценарий «История Wordstat». Then нет выдуманной точки, указана неполнота или конфликт. (test: internal/wordstat/dynamics_test.go)
- [x] Повторить `go test -count=1 ./internal/wordstat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 11: Регионы и города

**Files:** `internal/wordstat/distribution.go`, `internal/wordstat/distribution_test.go`, `internal/wordstat/testdata/regions.json`

**Depends on:** T-106, T-107

FR-011 · E2 · 3 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Не посылать фильтр regions методу распределения. Оставлять только поддерево страны и исходный affinityIndex.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/wordstat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Сопоставить GetRegionsDistribution с деревом и оставить только узлы нужной страны. Сохранять affinityIndex как отдельную метрику. (source: T-111)
- [x] Verify: AC-011-1: Given в ответе два города разных стран. When выбраны города одного рынка. Then возвращается только нужный город. (test: internal/wordstat/distribution_test.go)
- [x] Verify: AC-011-2: Given в ответе есть родитель и его потомки. When выполнен сценарий «Регионы и города». Then итог по ним не суммируется. (test: internal/wordstat/distribution_test.go)
- [x] Повторить `go test -count=1 ./internal/wordstat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 12: Лента текущих трендов

**Files:** `internal/trends/feed.go`, `internal/trends/feed_test.go`, `internal/trends/testdata/rs.xml`

**Depends on:** T-105

FR-012 · E2 · 4 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Учитывать namespace XML, код рынка, обе азбуки, диапазон трафика и пустую ленту. Не открывать ссылки из неё.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/trends` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Сформировать URL по коду страны, разобрать XML с пространством имён и даты RFC 1123, проверить соответствие географии. Сохранить текст диапазона. (source: T-112)
- [x] Verify: AC-012-1: Given лента RS содержит кириллицу и 100+. When вызван google_trending_now. Then исходный заголовок и отметка сохранены, нет запросов Wordstat. (test: internal/trends/feed_test.go)
- [x] Verify: AC-012-2: Given лента повреждена или для иной страны. When выполнен сценарий «Лента текущих трендов». Then ошибка отличается от корректной пустой ленты. (test: internal/trends/feed_test.go)
- [x] Повторить `go test -count=1 ./internal/trends` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 13: Подбор по словарю

**Files:** `internal/trends/filter.go`, `internal/trends/filter_test.go`, `internal/trends/lexicon.json`

**Depends on:** T-112

FR-013 · E2 · 5 ч · [02-tech-spec.md §4.2](../discovery/2026-12-29-search-stat/02-tech-spec.md). Тестировать точное вхождение целых токенов и классы словоформ из §2.4 модели. Exclude имеет приоритет.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/trends` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Реализовать границы токенов и фраз, локальный словарь словоформ, приоритет исключений, объяснение и явный режим без морфологии. (source: T-113)
- [x] Verify: AC-013-1: Given агент включил «мобильная связь» и исключил «вакансия». When получены «мобильной связи» и «вакансии в мобильной связи». Then проходит лишь первая тема, указан совпавший термин. (test: internal/trends/filter_test.go)
- [x] Verify: AC-013-2: Given у нового вызова другой словарь. When выполнен сценарий «Подбор по словарю». Then предыдущие термины не применяются. (test: internal/trends/filter_test.go)
- [x] Повторить `go test -count=1 ./internal/trends` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 14: Изменение спроса

**Files:** `internal/analysis/windows.go`, `internal/analysis/windows_test.go`

**Depends on:** T-110

FR-014 · E2 · 4 ч · [02-tech-spec.md §5.1](../discovery/2026-12-29-search-stat/02-tech-spec.md). На 29 декабря 2026 проверить окна сентябрь–ноябрь, июнь–август и те же три месяца прошлого года. Нулевая база исключает процент.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/analysis` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Ввести инъекцию времени и вычислять два темпа, абсолютные разницы и причины отсутствия процента на полных интервалах. (source: T-114)
- [x] Verify: AC-014-1: Given три суммы 4500, 3000 и 2250. When выбран период в три месяца. Then рост равен 50% и 100% соответственно. (test: internal/analysis/windows_test.go)
- [x] Verify: AC-014-2: Given база ноль или месяц пропущен. When выполнен сценарий «Изменение спроса». Then процент отсутствует с разными кодами причин. (test: internal/analysis/windows_test.go)
- [x] Повторить `go test -count=1 ./internal/analysis` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 15: Повторяющийся сезон

**Files:** `internal/analysis/season.go`, `internal/analysis/season_test.go`

**Depends on:** T-114

FR-015 · E2 · 4 ч · [02-tech-spec.md §5.1](../discovery/2026-12-29-search-stat/02-tech-spec.md). Проверить единичный всплеск, два июля с коэффициентом 24/13, равные пики, нулевой год и пропуск.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/analysis` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Сравнить одинаковые месяцы двух полных циклов. Отдельно выводить месяц пика, коэффициент и достаточность данных. (source: T-115)
- [x] Verify: AC-015-1: Given в двух годовых окнах пик июля 200 при остальных месяцах 100. When вычислена сезонность. Then июль проходит порог обоих лет. (test: internal/analysis/season_test.go)
- [x] Verify: AC-015-2: Given всплеск только в одном году или истории 23 месяца. When выполнен сценарий «Повторяющийся сезон». Then нет подтверждённого сезона. (test: internal/analysis/season_test.go)
- [x] Повторить `go test -count=1 ./internal/analysis` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 16: Объяснимое ранжирование

**Files:** `internal/analysis/rank.go`, `internal/analysis/rank_test.go`

**Depends on:** T-114, T-115

FR-016 · E2 · 5 ч · [02-tech-spec.md §5.1](../discovery/2026-12-29-search-stat/02-tech-spec.md). Сверить пример 12400 и 1800 из векторов. Не округлять баллы до сортировки. Отдельно проверить общий вес 0 и 1.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/analysis` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Применить фильтры до нормирования, общий балл и независимые сортировки. Зафиксировать разрешение ничьих и причины отбора. (source: T-116)
- [x] Verify: AC-016-1: Given объёмы 12400 и 1800 из примера. When нет отсечения и рост положителен только у второго. Then первый лидирует по объёму, второй по росту. (test: internal/analysis/rank_test.go)
- [x] Verify: AC-016-2: Given минимум 2000. When выполнен сценарий «Объяснимое ранжирование». Then во всех подборках второй отсутствует. (test: internal/analysis/rank_test.go)
- [x] Повторить `go test -count=1 ./internal/analysis` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 17: Адаптивный обход

**Files:** `internal/research/frontier.go`, `internal/research/frontier_test.go`

**Depends on:** T-108, T-116

FR-017 · E2 · 5 ч · [02-tech-spec.md §5.2](../discovery/2026-12-29-search-stat/02-tech-spec.md). Обработать одинаковые семена, цикл, приоритеты, history_limit=0 и пустую очередь. result_limit применяется после сбора.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/research` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Сделать детерминированную очередь с приоритетом по критерию агента, visited и защитой от циклов. Контролировать глубину, кандидатов и повторы. (source: T-117)
- [x] Verify: AC-017-1: Given A ведёт к B, B ведёт к A и C. When глубина меняется с 1 на 2. Then C появляется только при 2, повторного обхода A нет. (test: internal/research/frontier_test.go)
- [x] Verify: AC-017-2: Given на две ветки остался один вызов. When выполнен сценарий «Адаптивный обход». Then выбрана более приоритетная, причина остановки видна. (test: internal/research/frontier_test.go)
- [x] Повторить `go test -count=1 ./internal/research` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 18: Комплексный поиск

**Files:** `internal/service/topics.go`, `internal/service/topics_test.go`

**Depends on:** T-117, T-113

FR-018 · E2 · 5 ч · [02-tech-spec.md §5.2](../discovery/2026-12-29-search-stat/02-tech-spec.md). Одна ведомость на всё исследование. Без флага RSS выключен. Сбой запрошенной ленты при наличии данных Wordstat даёт partial.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/service` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Объединить источники идей по настройке, вести единый бюджет и историю, возвращать охват и частичный результат. Новые слова из ленты трактовать только как текст. (source: T-118)
- [x] Verify: AC-018-1: Given найдены 20 фраз, история трёх недоступна. When включены тренды. Then 17 успешных рядов, 3 причины, статус partial. (test: internal/service/topics_test.go)
- [x] Verify: AC-018-2: Given RSS отключён или недоступен. When выполнен сценарий «Комплексный поиск». Then в первом случае нет чтения, во втором сохранён Wordstat с предупреждением. (test: internal/service/topics_test.go)
- [x] Повторить `go test -count=1 ./internal/service` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 19: Возможности и отдельные идеи

**Files:** `internal/service/discovery.go`, `internal/service/discovery_test.go`

**Depends on:** T-108, T-112

FR-019 · E2 · 3 ч · [06-api-contracts.md §2.4](../discovery/2026-12-29-search-stat/06-api-contracts.md). Различить поддержку страны по дереву и реально полученный объём. Проверка возможностей не использует платных методов.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/service` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Реализовать search_capabilities и keyword_ideas. Различать настройку, найденную страну и наличие чисел. Возвращать происхождение результатов. (source: T-119)
- [x] Verify: AC-019-1: Given обе интеграции настроены. When запрошены возможности. Then проверены дерево и лента, нет платных вызовов. (test: internal/service/discovery_test.go)
- [x] Verify: AC-019-2: Given попытка запросить месячный объём у RSS. When выполнен сценарий «Возможности и отдельные идеи». Then unsupported_metric без обращения к платному API. (test: internal/service/discovery_test.go)
- [x] Повторить `go test -count=1 ./internal/service` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 20: Доступ каждого агента

**Files:** `internal/access/middleware.go`, `internal/access/middleware_test.go`

**Depends on:** T-102

FR-020 · E3 · 4 ч · [03-architecture.md §6](../discovery/2026-12-29-search-stat/03-architecture.md). Отсутствующий Origin допустим у авторизованного серверного клиента. Отзыв действует с перезапуска. Проверить до чтения тела.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/access` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Защитить маршрут до чтения тела и вызова сервисов. Проверять список origin, при смене конфигурации применять отзыв ключа. (source: T-120)
- [x] Verify: AC-020-1: Given два ключа действуют и один отозван. When конфигурация перезагружена. Then только оставшийся ключ допускается, отказ 401 до расходов. (test: internal/access/middleware_test.go)
- [x] Verify: AC-020-2: Given присутствует чужой Origin. When выполнен сценарий «Доступ каждого агента». Then 403 без показа секрета. (test: internal/access/middleware_test.go)
- [x] Повторить `go test -count=1 ./internal/access` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 21: Протокол и схемы

**Files:** `internal/mcpserver/tools.go`, `internal/mcpserver/tools_test.go`, `internal/mcpserver/schemas.json`, `go.mod`, `go.sum`

**Depends on:** T-111, T-118, T-119, T-120

FR-021 · E3 · 5 ч · [06-api-contracts.md §1](../discovery/2026-12-29-search-stat/06-api-contracts.md). Подключить github.com/modelcontextprotocol/go-sdk@v1.9.1. Импортировать схему из contracts/tools.json в пакет и проверять отсутствие расхождений. Тестировать оба протокола.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./internal/mcpserver` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Включить Streamable HTTP с проверкой доступа, типизированными обработчиками и одинаковыми схемами для всех клиентов. Использовать опубликованный контракт. (source: T-121)
- [x] Verify: AC-021-1: Given два клиента используют поддерживаемые ревизии. When получают список и запрашивают одинаковую метрику. Then доступно шесть инструментов и одинаковые данные на фикстурах. (test: internal/mcpserver/tools_test.go)
- [x] Verify: AC-021-2: Given аргумент вне схемы. When выполнен сценарий «Протокол и схемы». Then ошибка протокола или инструмента до внешнего вызова. (test: internal/mcpserver/tools_test.go)
- [x] Повторить `go test -count=1 ./internal/mcpserver` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 22: Готовность процесса

**Files:** `cmd/search-stat/main.go`, `cmd/search-stat/main_test.go`, `internal/ops/log.go`, `internal/ops/log_test.go`

**Depends on:** T-121

FR-022 · E4 · 4 ч · [03-architecture.md §9](../discovery/2026-12-29-search-stat/03-architecture.md). Ограничить до 16 вызовов, применить таймауты, GET /live и /ready, отмену при завершении. Активный ключ и тестовая фраза отсутствуют в stderr.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./cmd/search-stat` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Связать конфигурацию и обработчики, добавить сигналы, диагностические маршруты и редактирование журналов по списку разрешённых полей. (source: T-122)
- [x] Verify: AC-022-1: Given процесс запущен с валидным конфигом. When проверяют live и ready. Then ответы локальны, нет платных проб. (test: cmd/search-stat/main_test.go)
- [x] Verify: AC-022-2: Given отмена или завершение во время обхода. When выполнен сценарий «Готовность процесса». Then нет новых запросов, в логах нет фраз и секретов. (test: cmd/search-stat/main_test.go)
- [x] Повторить `go test -count=1 ./cmd/search-stat` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 23: Контроль бюджетов и неполных данных

**Files:** `tests/integration/faults_test.go`, `tests/integration/fixture.go`

**Depends on:** T-122

FR-023 · E4 · 4 ч · [22-test-strategy.md §15](../discovery/2026-12-29-search-stat/22-test-strategy.md). Управляемые дедлайны и барьер для параллельных агентов. Проверить освобождение резерва и отсутствие повторных отправок.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./tests/integration` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Сценарии сетевых ошибок, недоступной страны, пропусков истории, дедлайна, дубликатов и исчерпания бюджета на поддельных ответах. (source: T-123)
- [x] Verify: AC-023-1: Given два агента с разными фильтрами. When параллельно вызывают подбор. Then расход и набор кандидатов изолированы, обращения ограничены глобально. (test: tests/integration/faults_test.go)
- [x] Verify: AC-023-2: Given достигнут deadline при частичной выдаче. When выполнен сценарий «Контроль бюджетов и неполных данных». Then возвращены готовые данные, фоновой очереди нет. (test: tests/integration/faults_test.go)
- [x] Повторить `go test -count=1 ./tests/integration` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 24: Сквозная проверка

**Files:** `tests/integration/client_test.go`, `tests/integration/flows_test.go`, `tests/integration/load_test.go`, `scripts/coverage.sh`

**Depends on:** T-123

FR-024 · E5 · 5 ч · [22-test-strategy.md §10](../discovery/2026-12-29-search-stat/22-test-strategy.md). Запустить sh scripts/coverage.sh и SEARCH_STAT_PERF=1 go test -count=1 -run TestPerformance ./tests/integration/... . Сохранить измерение без race для проверки p95.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./tests/integration` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Связать SDK-клиент и независимый HTTP-сценарий через локальный TLS. Пройти все инструменты и измерить p95 на стабах. Добавить контроль покрытия. (source: T-124)
- [x] Verify: AC-024-1: Given прогон сценариев завершён. When сверены контракты и метрики. Then обе ревизии проходят, покрытие логики не ниже 80%. (test: tests/integration/client_test.go)
- [x] Verify: AC-024-2: Given нарушен порог покрытия или форма ответа. When выполнен сценарий «Сквозная проверка». Then проверка завершается ошибкой. (test: tests/integration/client_test.go)
- [x] Повторить `go test -count=1 ./tests/integration` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 25: Переносимый образ

**Files:** `Dockerfile`, `.dockerignore`, `scripts/container-smoke.sh`, `Makefile`

**Depends on:** T-122

FR-025 · E5 · 4 ч · [12-dev-runbook.md §9](../discovery/2026-12-29-search-stat/12-dev-runbook.md). Взять Dockerfile и .dockerignore из 00-bootstrap. Проверить два запуска одного image id и отрицательный сценарий. Выполнить sh scripts/container-smoke.sh.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `sh scripts/container-smoke.sh` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Перенести заготовки из комплекта. Проверить запуск с двумя конфигурациями, без сети поставщиков и секретов образа. Убирать только тестовые ресурсы. (source: T-125)
- [x] Verify: AC-025-1: Given один образ запущен с двумя наборами параметров. When проверены health и авторизация. Then оба запуска работают без пересборки, UID непривилегированный. (test: scripts/container-smoke.sh)
- [x] Verify: AC-025-2: Given ключи отсутствуют. When выполнен сценарий «Переносимый образ». Then процесс завершён до обработки запросов. (test: scripts/container-smoke.sh)
- [x] Повторить `sh scripts/container-smoke.sh` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 26: Готовность к приёмке

**Files:** `scripts/release-check.sh`, `tests/integration/release_test.go`, `docs/acceptance.md`

**Depends on:** T-124, T-125

FR-026 · E5 · 3 ч · [12-dev-runbook.md §14](../discovery/2026-12-29-search-stat/12-dev-runbook.md). Выполнить sh scripts/release-check.sh. Отразить проверенные критерии отдельно от двух неподтверждённых реальных рынков.

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Запустить `go test -count=1 ./tests/integration` на минимальном каркасе. Проверить, что тесты падают из-за недостающего поведения.
- [x] Подготовить воспроизводимую локальную проверку двух рынков и форму протокола реального запуска. Автоматический этап работает только с фикстурами. (source: T-126)
- [x] Verify: AC-026-1: Given локальная проверка прошла без учётных данных. When сформирован отчёт. Then раздельные результаты RU и RS, реальные вызовы помечены как не выполненные. (test: tests/integration/release_test.go)
- [x] Verify: AC-026-2: Given нет подтверждения точности или покрытия. When выполнен сценарий «Готовность к приёмке». Then статус готовности к реальному выпуску не выставлен. (test: tests/integration/release_test.go)
- [x] Повторить `go test -count=1 ./tests/integration` и специальные проверки шага. Упростить код без изменения результата.
- [x] run validation commands - must pass before next task

### Task 27: Verify acceptance criteria

**Files:** `tests/integration/flows_test.go`, `tests/integration/release_test.go`, `docs/acceptance.md`

**Depends on:** T-126

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Проверить полное соответствие 26 FR и 52 AC выполненным тестам. Для пробелов сначала воспроизвести отказ, затем исправить причину.
- [x] Повторить проверки доступа, обоих клиентов и всех шести инструментов, бюджетов, примеров и отзыва ключа. Убедиться, что нет сетевых обращений к поставщикам.
- [x] Выполнить `sh scripts/coverage.sh`, `sh scripts/container-smoke.sh`, `sh scripts/release-check.sh` и измерение T-124. Записать покрытие и p95. При результате ниже 80% покрытия шаг не завершать.
- [x] Проверить отсутствие секретов и временных сборок. Реальная приёмка остаётся за владельцем.
- [x] run validation commands - must pass before next task

### Task 28: Update documentation

**Files:** `README.md`, `docs/acceptance.md`, `tests/integration/client_test.go`

**Depends on:** Task 27

- [x] write tests for new/changed functionality (success cases)
- [x] write tests for error/edge cases
- [x] Проверить примеры README на локальном клиенте. Включить быструю проверку exact, отсутствие совпадения, подбор тем и предел затрат.
- [x] Описать запуск Docker, отдельные секреты, профили MCP, лимиты, порядок отзыва, диагностику и локальные проверки. Указать, что Google даёт всплески по стране.
- [x] Сверить инструкции с итоговыми путями и фактическими командами. Явно отметить все неподтверждённые реальные проверки и условия публикации.
- [x] run validation commands - must pass before next task

## Technical Details

Исходные замеры T-124 получены локально на TLS с Go 1.27.5 без -race, с задержкой заглушек 20 мс, 3 прогревами и 20 замерами на сценарий. p95 (19-й замер после сортировки) для keyword_metrics — 202,358 мс, для topic_candidates с 25 платными вызовами на заглушках — 2,625 с. Покрытие внутренних пакетов — 95,6%. Последующие замеры приведены в [протоколе приёмки](../acceptance.md).

У каждого инструмента один контекст с дедлайном, счётчиком и картой одинаковых обращений.
Контрактные примеры включают точную фразу и отсутствие совпадения. Проверять выражение в поле expression и count из results.
Месячные ряды используют broad. Перенос ограничений exact в месячную историю недопустим.
Для формирования одного вызова в новом профиле использовать маршрут POST /mcp и заголовки из §1 [контракта](../discovery/2026-12-29-search-stat/06-api-contracts.md).


```json
{
  "jsonrpc": "2.0",
  "id": 7,
  "method": "tools/call",
  "params": {
    "_meta": {
      "io.modelcontextprotocol/protocolVersion": "2026-07-28",
      "io.modelcontextprotocol/clientInfo": {
        "name": "editor",
        "version": "1.0.0"
      },
      "io.modelcontextprotocol/clientCapabilities": {}
    },
    "name": "keyword_metrics",
    "arguments": {
      "market": "RU",
      "phrases": [
        "мобильный интернет"
      ],
      "window": "rolling_30d",
      "match": "exact"
    }
  }
}
```

Учитывать стоимость в целых копейках. Для 2 топов, 1 истории и 1 распределения сумма 11 копеек.
В расчётах Go использовать указатели для необязательных чисел. Ключ дедупликации и тип Point см. в [§10](../discovery/2026-12-29-search-stat/05-data-model.md).

## Post-Completion

Владелец проверяет изменения в изолированном окружении. После отдельного разрешения провести живые пробы RU и RS по [§14](../discovery/2026-12-29-search-stat/12-dev-runbook.md).
Решение о площадке, домене, сертификате, секретах и публикации остаётся у владельца. Платных запросов и деплоя в этом плане нет.
