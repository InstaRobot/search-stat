# Приёмка search-stat

## Локальная проверка

Из корня проекта с установленным Go и зависимостями в локальном кэше выполните
`sh scripts/release-check.sh`. Ключи и конфигурация поставщиков не нужны.
Тест вызывает MCP через локальный TLS. Ответы Wordstat и Google Trends RSS
возвращает тестовый транспорт. Для обеих стран проверяются выбор региона
из дерева, выражение exact, частота из строки результата (7 при общем числе 20)
и страна ленты RSS. Числа и идентификаторы регионов вымышлены.

Результат локального запуска для T-126

```text
RU fixtures=pass live=unverified live_calls=0
RS fixtures=pass live=unverified live_calls=0
release=blocked
```

Код выхода 0 означает, что обе проверки на фикстурах прошли.
При ошибке или пропуске рынка код ненулевой, подробности идут в stderr.
Точность и покрытие реальных рынков не подтверждены. Выпуск закрыт.

## Итоги локальной проверки 29 декабря 2026 года

Go 1.27.5, darwin/arm64. Прошли `make check` с проверкой гонок и `git diff --check`.
По результату `sh scripts/coverage.sh` покрыто 95,6% операторов внутренних пакетов при пороге 80%.

Оба клиента прошли 19 примеров для шести инструментов через локальный TLS.
В примерах exact для rolling_30d сверены строки и расход, включая повтор фразы,
отсутствие совпадения и нулевой бюджет. При нулевом бюджете нет даже запроса дерева.
После перезапуска отозванный ключ получил 401, сохранённый ключ — 200, чужой Origin — 403.

Замеры `SEARCH_STAT_PERF=1 go test -count=1 -v -run TestPerformance ./tests/integration/...`
проведены без проверки гонок с задержкой заглушки 20 мс. После трёх прогревов
для каждого сценария взят 19-й результат из 20 отсортированных замеров.

| Сценарий | p95 | Предел |
|---|---:|---:|
| keyword_metrics, одна фраза | 202,029 мс | 1 с |
| topic_candidates, 25 платных вызовов на заглушках | 2,626 с | 5 с |

`sh scripts/container-smoke.sh` проверил состав слоёв, UID 65532, доступ и состояние
процесса с двумя конфигурациями одного образа и отказ при отсутствии ключа.
В тестах поставщиков заменяли локальные транспорты, в контейнере источники отключены.
Повторный запуск `sh scripts/release-check.sh` подтвердил результат выше для RU и RS.

## Матрица локальной приёмки

В каждой строке указаны тесты для двух [критериев требования](discovery/2026-12-29-search-stat/13-tickets.json).
Например, у FR-009 первый тестовый столбец соответствует AC-009-1, второй — AC-009-2.
Имена Go-тестов приведены без префикса Test. Пути к сценариям отсчитываются от scripts/.

| Требование | AC …-1 | AC …-2 |
|---|---|---|
| FR-001 | Version | FormatCheckRejectsUnformattedFile |
| FR-002 | Load | Invalid |
| FR-003 | CandidateEvidence | RequestKeys |
| FR-004 | ExactBudget | UnlimitedMoney |
| FR-005 | SharedLimits | SingleAttempt, NetworkFailures |
| FR-006 | MarketScope, ReleaseMarket | NoGlobalFallback |
| FR-007 | Expression | ExpressionRestrictions, KeywordHistory |
| FR-008 | TopEvidence | InvalidTop |
| FR-009 | RollingExact, AC024_1_Clients | RollingMiss, AC024_1_Clients |
| FR-010 | MonthlyHistory | MonthlyHistory, HistoryConflict |
| FR-011 | Distribution | Distribution |
| FR-012 | SerbianFeed | FeedFailures, InvalidFeed |
| FR-013 | FilterPhrases | FilterPerCall |
| FR-014 | DemandWindows | IndependentBases |
| FR-015 | RecurringJuly | UnknownSeason, SeasonThresholdAndTie |
| FR-016 | RankExample | RankExample |
| FR-017 | DepthCycle | LastCallPriority |
| FR-018 | TopicHistory | TopicsOptionalFeed |
| FR-019 | FreeCapabilities | FreeCapabilities |
| FR-020 | AccessAfterRestart/revoked, AccessAfterRestart/retained | AccessAfterRestart/foreign |
| FR-021 | AC024_1_Clients | AC024_2_InvalidField |
| FR-022 | Health | ShutdownAndCapacity, LogAllowlist, PartialDeadline |
| FR-023 | ConcurrentAgents | PartialDeadline |
| FR-024 | AC024_1_Clients, Performance, coverage.sh | AC024_2_Coverage, AC024_2_ResponseShape |
| FR-025 | container-smoke.sh (author и editor) | container-smoke.sh (missing) |
| FR-026 | ReleaseMarket, AC026_ReleaseReport/both | AC026_ReleaseReport/missing, AC026_ReleaseReport/failed |

## Протокол реальной проверки

Заполнять только после отдельного разрешения владельца на платные пробы.
Указать версию сборки, дату согласования и проверяющего. Для каждого вызова
добавить строку без ключей, исходных фраз и содержимого запросов.
Записывать количество обращений по каждому методу, включая бесплатные.

| Рынок | Время UTC | Инструмент и режим | Ожидание | Наблюдение | Методы и число вызовов | Оценка, коп. | Итог |
|---|---|---|---|---|---|---|---|
| RU | — | — | — | — | — | — | Не выполнено |
| RS | — | — | — | — | — | — | Не выполнено |

Для каждого рынка отдельно выполнить [регламент §14](discovery/2026-12-29-search-stat/12-dev-runbook.md#14-first-deploy-checklist).

- Сверить тариф, права, страну в дереве и ленту RSS. Пустая лента не подтверждает наличие темы.
- В keyword_metrics проверить exact для обычной фразы, перестановки, другой словоформы и варианта с предлогом. Бюджет 8 коп. Сопоставить условия в интерфейсе и строки API, подтвердить хотя бы одно положительное совпадение.
- Проверить keyword_ideas, месячную историю broad в keyword_metrics и keyword_regions с бюджетами 2, 2 и 5 коп. Сверить даты, устройство, подписи и смысл доли. Убедиться, что для месячной истории с точными операторами платного вызова нет.
- Для topic_candidates включить RSS, задать глубину 1, бюджет 6 коп. и предел в три платных обращения. Проверить происхождение, охват, раздельные показатели и причину остановки.

По расчёту регламента без повторов предел составляет 23 коп. на страну и 46 коп. на обе страны.

| Подтверждение | RU | RS |
|---|---|---|
| API и тариф | Нет | Нет |
| Точность | Нет | Нет |
| Покрытие страны и RSS | Нет | Нет |

До допуска также подтвердить оба профиля MCP через реальный HTTPS, отзыв ключа,
недоступность служебных маршрутов извне и отсутствие секретов в журналах.
Пока нет всех подтверждений по обеим странам и доступу, выпуск закрыт.
