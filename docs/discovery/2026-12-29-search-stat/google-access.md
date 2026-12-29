# Google для search-stat — как получить месячную частотность

Владелец отложил Google Ads API до следующего этапа. В первой версии Google представлен
[официальными лентами Trends](./00-references.md). Этот документ разбирает будущую возможность
получать помесячные оценки по произвольным фразам.

## Результат проверки 29 декабря 2026 года

В одном существующем проекте владельца в [Google Ads API Overview](https://console.cloud.google.com/google/ads-apis/overview)
после обновления Chrome и Safari показали **Explorer**. В обоих браузерах был выбран один и тот же проект.
Сведения о доступе в других проектах и о прежнем developer token остаются неизвестными.

На рабочих аккаунтах доступно до 2 880 операций в сутки. [Ограничения Explorer](https://developers.google.com/google-ads/api/docs/api-policy/access-levels)
закрывают `KeywordPlanIdeaService` независимо от остатка квоты. Агент пока не получит помесячные оценки
через `GenerateKeywordHistoricalMetrics` и идеи через `GenerateKeywordIdeas`.
При таком уровне доступа MCP должен сообщать об ограничении источника. Нулевую частотность возвращать нельзя.

Следующая ступень — **Basic**. В [Google Auth Platform → Branding](https://console.cloud.google.com/auth/branding)
консоль показала «Google Auth Platform not configured yet». Общая подсказка о проверке бренда
на странице повышения доступа видна даже после успешной проверки. Статус сверяли в самом разделе Branding.
Настройки не меняли, заявки не отправляли, поисковые метрики не запрашивали.

Сначала следует [уточнить у Google допустимость самостоятельного SEO](#вопрос-в-google-ads-о-праве-использования).
При положительном ответе выбрать проект для сервиса, настроить Google Auth Platform, пройти проверку бренда
и запросить Basic. Проверенный проект не выбран для развёртывания сервиса.

## Что можно обещать агенту

Для оценки числа поисков по произвольным фразам у Google есть
[исторические показатели Keyword Planner](https://developers.google.com/google-ads/api/docs/keyword-planning/generate-historical-metrics)
в Google Ads API. Данные приблизительные. Google может сгруппировать близкие формы слов.
[Данные планировщика округляются](https://support.google.com/google-ads/answer/3022575?hl=en).
Частотность не следует подписывать как точное число поисков или число уникальных людей.

**Открыто главное ограничение.** Для проекта заявлены SEO и подбор тем для собственных сайтов.
[Правила Google](https://support.google.com/adspolicy/answer/6169371?hl=en) распространяются и на MCP.
Среди перечисленных одобренных целей — создание и ведение кампаний Google Ads, улучшение работы с ними
и отчётность в интересах рекламодателей. Самостоятельный редакционный подбор тем там не указан.
Оговорка о внутренней автоматизации касается предоставления программного доступа третьим лицам.
Её недостаточно, чтобы подтвердить одобрение иной цели использования.

Публично подтверждённого способа получать через официальный API Google **число поисков в месяц
для чистого SEO по произвольным фразам в обеих странах** в проверенных источниках не найдено.
Это не утверждение, что Google отклонит индивидуальный запрос. Перед подключением Google Ads нужно раздельно
проверить допустимость сценария, технический доступ и наличие данных.

## Путь 1. Доступ к Google Ads API существовал до 09.09.2026

1. Определить, какой проект Google Cloud использовался для OAuth-клиента или сервисного аккаунта
   прежней интеграции. Наличие рекламного кабинета и оплаченных кампаний само по себе ничего не говорит об уровне API.
2. Открыть [Google Ads API Overview](https://console.cloud.google.com/google/ads-apis/overview) в нужном проекте.
   [Миграция Google](https://developers.google.com/google-ads/api/docs/api-policy/developer-token)
   перенесла уровни на связанные проекты по активности за предыдущие 90 дней. Старый токен в запросах API игнорируется.
   Уровень проверяется в каждом проекте отдельно. Если проект остался на Test или Explorer, применим путь 2.
3. Для Standard проверить назначенную категорию использования. Reporting не даёт доступ к планированию.
   Категорию исследования ключей Google связывает с созданием и ведением кампаний.
   Для Basic также действует общее требование использовать сервис по одобренной цели.
4. Для уточнения цели предусмотрена [форма Google Ads API Compliance](https://support.google.com/adspolicy/contact/contact_ads_api),
   пункт **Policy (or RMF) question**. По [инструкции Google](https://developers.google.com/google-ads/api/support/compliance)
   нужны контактный адрес из API Center и идентификатор управляющего аккаунта (MCC), связанного с прежним developer token.
   Это требование формы. Сам ключ передавать в обращении не нужно.
5. Если есть письмо от команды проверки по заявке, [Google также рекомендует ответить на него](https://developers.google.com/google-ads/api/docs/best-practices/overview).
   Сохранить ответ о допустимой цели отдельно от токенов. При изменении ранее одобренного назначения следовать
   ссылке на изменение описания инструмента из правил Google.

## Путь 2. Новый проект, только кабинет или прежнего токена не было

1. Проверить [страницу API проекта](https://console.cloud.google.com/google/ads-apis/overview).
   Если активного доступа нет, для новой интеграции нужен собственный проект Google Cloud с включённым Google Ads API.
   Новые developer token и MCC для старта не требуются. Уровень Test ограничен
   [тестовыми аккаунтами](https://developers.google.com/google-ads/api/docs/best-practices/test-accounts).
2. [Explorer и Basic](https://developers.google.com/google-ads/api/docs/api-policy/access-levels) различаются доступными методами.
   Explorer позволяет выполнять до 2880 операций в сутки на рабочих аккаунтах, но закрывает
   `KeywordPlanIdeaService`. Для планировщика на рабочем аккаунте нужен как минимум Basic.
3. Перед новой заявкой Basic требуется [проверка бренда](https://developers.google.com/google-ads/api/docs/api-policy/brand-verification).
   В Google Auth Platform проверяются Audience и Branding. Google описывает внешний тип приложения
   и статус In production для запуска проверки. Для изолированного эксперимента нельзя без согласования
   переключать существующее приложение компании. Проверенный ранее бренд не требует повторения процедуры без причины.
4. В разделе Upgrade access level запрашивается Basic. Лимит — до 15 000 операций в сутки.
   Проверка может проходить автоматически. Уровень Standard сам по себе не улучшает точность данных.
   Указывать фактическую цель сервиса. Запуск рекламной кампании или указание фиктивного назначения
   для получения доступа не входит в план.
5. Без старого developer token [прежняя форма Compliance недоступна](https://developers.google.com/google-ads/api/support/compliance).
   Если есть переписка с командой проверки, использовать её для уточнения цели. Если ответа нет, а система
   автоматически повысила уровень, технический допуск не снимает вопрос о применении для SEO.
   Публичный канал, гарантирующий предварительное согласование этой цели новому проекту, не подтверждён.
6. После подтверждения сценария для вызова нужны OAuth 2.0, разрешения к целевому клиентскому аккаунту и его ID.
   [Заголовок login-customer-id](https://developers.google.com/google-ads/api/rest/auth) нужен при доступе через менеджера.
   При прямом доступе к клиенту он не требуется. Для планирования не требуется создавать объявление.
   Доступ к веб-интерфейсу планировщика [может требовать платёжных данных](https://support.google.com/google-ads/answer/7337243?hl=en).

## Что проверять по России и Сербии

Из последнего на дату проверки [справочника географий](https://developers.google.com/google-ads/api/data/geotargets)
прочитан официальный [CSV от 6 октября 2026 года](https://developers.google.com/static/google-ads/api/data/geo/geotargets-2026-10-06.csv.zip).
Выбраны строки с типом Country. Идентификаторы языка сверены с
[кодами Google Ads](https://developers.google.com/google-ads/api/data/codes-formats#languages).

| Рынок | Строка страны в CSV | Ресурс региона | Языковой фильтр для контрольного запроса |
|---|---|---|---|
| Россия | RU, Russia, Active | `geoTargetConstants/2643` | `languageConstants/1031` для русского |
| Сербия | RS, Serbia, Active | `geoTargetConstants/2688` | `languageConstants/1035` для сербского |
| Русскоязычные фразы в Сербии | RS, Serbia, Active | `geoTargetConstants/2688` | `languageConstants/1031` для русского |

Статус Active подтверждает наличие в справочнике. Он не подтверждает наличие свежих данных.
[Google сообщает о приостановке показов в России и прогнозов Reach Planner](https://support.google.com/google-ads/answer/9427120?hl=en-WS).
Это иной продукт и операция. Делать вывод о наличии или полном отсутствии исторической
статистики Keyword Planner по этому сообщению нельзя.

## Проверка под разрешённым аккаунтом

По [истории версий](https://developers.google.com/google-ads/api/docs/release-notes) на дату исследования
актуальна v26.3, путь REST использует v26. Методы проверены по
[официальному описанию сервиса](https://raw.githubusercontent.com/googleapis/googleapis/master/google/ads/googleads/v26/services/keyword_plan_idea_service.proto).
Этот раздел описывает будущую проверку. Запросы к аккаунтам не выполнялись.

1. Сравнить две отдельные выборки по странам. Для каждой использовать общую многозначную фразу с ожидаемым
   массовым спросом, фразу про целевую тему, близкую словоформу и редкий запрос. Подходящие контрольные
   слова — «погода» и «vremenska prognoza». Отдельно проверить русский текст для Сербии.
2. Вызвать `KeywordPlanIdeaService.GenerateKeywordHistoricalMetrics`. Установить `GOOGLE_SEARCH`,
   чтобы исключить партнёров, один регион и один языковой фильтр на выборку. По
   [контракту](https://developers.google.com/google-ads/api/reference/rpc/v26/GenerateKeywordHistoricalMetricsRequest)
   язык отбирает ключи, отнесённые к языку. Он не устанавливает родной язык пользователя.
3. Для повторяемой проверки запросить историю с сентября 2025 по ноябрь 2026 включительно.
   Это 15 месяцев для сравнения последних трёх полных месяцев с предыдущими тремя и прошлой осенью.
   По умолчанию возвращается до 12 месяцев, заданный диапазон возможен в пределах четырёх лет.
   Фактическое покрытие может быть короче. [Поле monthly_searches](https://raw.githubusercontent.com/googleapis/googleapis/master/google/ads/googleads/v26/common/keyword_plan_common.proto)
   может отсутствовать, когда данных за месяц нет.
4. Проверить `text`, `close_variants`, `avg_monthly_searches` и `monthly_search_volumes`.
   Одну группу близких вариантов считать один раз. Отдельно записать дату последней точки,
   пропуски, реальный ноль, отказы доступа и объединённые варианты. Среднее не заменяет отсутствующий месяц.
5. Для рекомендаций проверить [GenerateKeywordIdeas](https://developers.google.com/google-ads/api/docs/keyword-planning/generate-keyword-ideas).
   Он принимает до 20 исходных фраз и может вернуть исторические метрики вместе с идеями.
   [Квота методов](https://developers.google.com/google-ads/api/docs/best-practices/quotas) ограничена одним запросом
   в секунду на клиентский аккаунт. Для проверочного прогона выполнять вызовы последовательно.
6. В протоколе записать рынок, дату, доступную глубину, текстовую группу, наличие чисел и успешность
   получения идей. Если российская выборка пуста, а сербская работает, не выдавать глобальные числа
   или русские запросы из Сербии за российские. Повторить только с контрольными фразами и проверить
   настройки. Успешный HTTP-ответ с пустым набором не подтверждает работоспособность источника.

### Пример тела запроса для Сербии

Для будущего контрольного вызова `customers.generateKeywordHistoricalMetrics` сербский рынок
и язык указаны независимо. [Границы периода](https://raw.githubusercontent.com/googleapis/googleapis/master/google/ads/googleads/v26/common/dates.proto)
включают оба крайних месяца. ID клиента передаётся в пути, секреты в пример не входят.

```json
{
  "keywords": ["vremenska prognoza", "internet u Turskoj", "eSIM za Tursku", "интернет у Турској"],
  "geoTargetConstants": ["geoTargetConstants/2688"],
  "language": "languageConstants/1035",
  "keywordPlanNetwork": "GOOGLE_SEARCH",
  "historicalMetricsOptions": {
    "yearMonthRange": {
      "start": {"year": "2025", "month": "SEPTEMBER"},
      "end": {"year": "2026", "month": "NOVEMBER"}
    }
  }
}
```

Для сравнения русского текста в России и Сербии использовать в обоих вызовах одинаковые
`keywords` со значениями «погода», «интернет в турции», «esim для турции» и «как установить esim для турции»,
а также язык `languageConstants/1031`. Менять только страну. Если языковой фильтр отсекает ключ,
разрешена отдельная диагностическая выборка без него с явной пометкой о поиске по всем языкам.
Это не замена исходной выборке.

## Вопрос в Google Ads о праве использования

Английский текст для формы Compliance или ответа на письмо проверки. Не отправлен.

> We are evaluating a private, read-only MCP service for our own websites. Our internal AI agents would use GenerateKeywordHistoricalMetrics and GenerateKeywordIdeas to compare estimated monthly search volumes, seasonality and related phrases by country. The purpose is organic SEO and editorial planning for our websites and blogs. The tool would not create or manage Google Ads campaigns. We would not sell the data or provide API access to third parties.
>
> The service would run only on request and would retain neither queries nor results between calls. Is this standalone editorial use permitted under Google Ads Developer Policies? If so, which access level and approvals would we need? Are there restrictions on showing these results to our own internal agents? If this use is outside the approved scenarios, is there an official Google API for obtaining monthly keyword search volume estimates for editorial planning?

## Заявка Google Trends для тестовой среды

[Форма Google Trends API](https://docs.google.com/forms/d/e/1FAIpQLSfiP3XUUWGr4CkYk1oJHpthCAcAw2kL0UaE6p7tq3ZoxFiLtA/viewform)
прямо относит SEO к коммерческому использованию. Google отбирает участников и указывает,
что альфа предназначена для тестовой среды. Гарантий доступности и поддержки нет.
[Trends возвращает относительный интерес](https://developers.google.com/search/blog/2025/07/trends-api).
Допуск к альфе не даёт числовую месячную частотность и сам по себе не разрешает рабочий выпуск.

Для формы нужны имя и фамилия, адрес организации для связи, Gmail с доступом к Google Cloud Project ID,
сам ID проекта, сайт и тип организации. Для текущей задачи подходит Commercial. Выбор между
Private company и Independent developer зависит от того, кто подаёт заявку.
Фактическую дату начала тестов и формат обратной связи определяет заявитель.
Google просит направлять по одной заявке на проект. Отправка подразумевает согласие тестировать
сервис и давать обратную связь. Пароли и ключи для формы не нужны.

Английский вариант описания сценария. Не отправлен.

> We would like to test the Google Trends API in a private development environment for a multilingual editorial research tool. We plan to compare search interest in candidate article topics for our own websites and blogs, starting with Russia and Serbia. For instance, we would compare travel connectivity topics in Russian and Serbian, including Cyrillic and Latin spellings, in each supported country.
>
> Internal AI agents would request time series through a read-only MCP service. We would compare complete months and the same periods a year earlier to distinguish seasonal spikes from sustained growth. We would keep Google’s relative interest separate from query counts reported by other search engines. We would test regional coverage, low-volume terms, missing observations and consistency across repeated requests. Our feedback would include reproducible examples of coverage gaps, unexpected responses and documentation issues.

## Границы первой версии

Для выпуска нужны работающие Wordstat API и Google Trends RSS. Доступ к альфе Trends API
и повышение Google Ads до Basic для этого не требуются. Допустимость самостоятельного SEO
в Google Ads и наличие свежих чисел для обеих стран останутся вопросами следующего этапа.
Search Console, неофициальные API и сторонние базы исключены.
[Решения интервью](./interview.md) и [выжимка по источникам](./00-references.md) хранятся рядом.
