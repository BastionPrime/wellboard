# WellBoard Client — [версия](VERSION)

`wellboard` (менеджер `cmd/wellboard-v0`, `cmd/profile-helper`, UI и rpcd)
требует `wellboard-core` той же версии из `core/`. Интеграция LuCI —
`luci-app-wellboard`. Внешний пакет Nikki не нужен. GPL-3.0-only.
Procd и redirect адаптированы из [OpenWrt-nikki](https://github.com/nikkinikki-org/OpenWrt-nikki/tree/2f47af550bc2562f103b4966f494e456b0e0b931/nikki/files) (GPL-3.0).
`make manifest` собирает по два ELF на архитектуру и записывает `dist/manifest.json`.
В пакете `wellboard` — ссылка на `profile`: обработчик запускается отдельным процессом по прежнему пути `/usr/libexec/wellboard/profile`. `cmd/profile-helper` остаётся отдельной точкой входа для инструментов разработки.
## WellBoard Client 1.0.5-r133 для Banana Pi BPI-R4

Это предварительная сборка для OpenWrt 25.12.6, mediatek/filogic,
`aarch64_cortex-a53`. Интерфейс открывается в LuCI → Службы → WellBoard.
Отдельный веб-порт не нужен. При включении и выключении LuCI отправляет
команду один раз и затем проверяет её результат. При обрыве связи повторяется
опрос, а не команда. Выключение подтверждается только после проверки служб
и снятия правил перехвата.

**Если на роутере уже работает Nikki, не запускайте установку по инструкции
ниже.** `wellboard-core` конфликтует с пакетами `nikki` и `nikki-mihomo`.
Просто остановить службу недостаточно. Установщик не переносит подписки,
правила и активные подключения. Не удаляйте действующие пакеты ради проверки.

В RC133 отдельная программа восстановления (recovery) переносит из резервной
копии Nikki и WellBoard подписки, серверы и поддерживаемые правила в отдельный
профиль. Для чтения UCI нужны `ucode` и `ucode-mod-uci`. Если цель правила
неоднозначна или выбор группы нельзя подтвердить, перенос останавливается.
Сначала проверьте маршруты и возврат к прежним службам. Сторонние пакеты для
отката в комплект не входят.

В редакторе правил поле «Вариант маршрута» сохраняет выбор из Nikki. Например,
в одном меню могут быть автоматический выбор доступного VPN, ручной выбор
сервера, прямой выход через провайдера (`DIRECT`) и ручной выбор из подписки.
Действует один вариант. Смена сервера внутри группы затрагивает все правила
этой группы. `DIRECT` включается только по явному выбору.

Если в автоматической группе недоступны все серверы, новые TCP- и UDP-соединения
через эту группу блокируются (`BLOCK`). Опрос продолжается даже без трафика.
При интервале 60 секунд и тайм-ауте 5 секунд клиент каждую минуту проверяет
серверы, отводя до 5 секунд на ответ каждого. Как только проверка подтвердит
доступность сервера, новые подключения через группу возобновятся автоматически.

### Переход с Nikki: отдельный recovery

При штатной остановке прежний WellBoard может дописать в журнал строку
`shutting down`. Перед заменой пакетов recovery сверяет исходные байты журнала
и фиксирует результат остановки в защищённом файле `shutdown.wbk` рядом с
`journal.wbk`. При возврате он восстанавливает журнал вместе с этой строкой.
Исходный архив сохраняется отдельно. Если изменились другие строки или кэш
Nikki, проверка перед заменой пакетов останавливает переход.

Для этой операции нужен `wellboard-recovery-1.0.5-r133-aarch64_cortex-a53`
из того же предварительного выпуска. Он привязан к конкретным трём APK и
`flock-2.41.5-r1.apk` из репозитория OpenWrt 25.12.6 для `aarch64_cortex-a53`
(SHA256 `09baeb293e12f7bbae97a431a5ebf0da623dbc62e1920f19cb5476a20414c474`).
Собирайте пакеты и recovery из одной ревизии исходников. Сначала подготовьте
три APK и установщик в `$DIST` по инструкции «Сборка из исходников». Затем
соберите recovery с этими файлами и кэшами Go в `.build/gocache` и `.build/gopath`.
В `$FLOCK_APK` укажите путь к проверенному пакету `flock`, в `$NEW_OUTPUT` —
путь к новому каталогу. Результат — `$NEW_OUTPUT/profile`:

```sh
python3 scripts/build-recovery.py 1.0.5-r133 "$DIST" "$NEW_OUTPUT" --manual-flock "$FLOCK_APK"
```

Режим предназначен для прежнего WellBoard, установленного вручную, и
индексированных APK Nikki с `mihomo-alpha`. Оператор заранее проверяет
независимый доступ к роутеру, резерв исходной программы и контроллера LuCI,
комплект старых пакетов вместе с исходным `packages.adb`, точные версии
зависимостей и место на диске. Для проверки LAN нужен отдельный сетевой
контекст `wbclient` с одноимённым интерфейсом и парным `wbprobe` на мосту LAN.
Зарезервируйте клиенту один IPv4-адрес в подсети выбранного шлюза. Передайте
адрес шлюза без маски. Если у `lan` несколько адресов, клиент и шлюз должны
быть в одной подсети с одинаковой маской. Внутри `wbclient` нужны только `lo`,
интерфейс `wbclient` и два маршрута IPv4: в свою подсеть и по умолчанию через
этот шлюз. При двух WAN проверьте, что оба подключены и у каждого есть своя
таблица `mwan3` с рабочим маршрутом по умолчанию.

1. `migrate-manual-backup` сохраняет настройки, данные и состав служб.
   Нужны `restore_verified=true` и `backup_id` этой операции. Закрытый каталог
   `/root/wb-recovery` и комплекты восстановления сохраняют до приёмки.
2. `migrate-manual-install-preflight` сверяет копию, пакеты, профиль и топологию.
   Только при `error=backup_source_changed` и `reason=nikki_cache_only` можно
   выполнить `migrate-manual-backup --refresh-cache=<backup_id>`. Recovery
   повторно проверит, что изменился только кэш Nikki, и сохранит предыдущую
   копию. Дождитесь `restore_verified=true` и повторите проверку с новым
   `backup_id`. При других расхождениях сначала выясните, что изменилось.
   `migrate-manual-trial` с подтверждением временного переключения проверяет
   интернет с роутера и из LAN и возвращает прежние службы. Проверьте
   `before_verified=true`, `trial_verified=true` и `return_verified=true`.
   Затем повторите `migrate-manual-backup` и `migrate-manual-install-preflight`.
   Для постоянной установки используйте новый `backup_id` и новое подтверждение.
3. `migrate-manual-install` требует отдельного `--confirm-permanent-switch=<backup_id>`.
   После проверки подключения, основных VPN-выходов и управления через rpcd
   при успехе возвращает `installed=true` и `install_authorized=true`.
4. После загрузки восстановите только тестовый LAN-клиент. Проверьте
   `migrate-manual-verify-installed <backup_id> <gatewayIPv4>`, статус в LuCI
   и доступ через нужные направления. Для проверки возврата до изменения
   первой ревизии нужен тот же набор архивов, APK и исходный журнал.

В параметрах ниже `backup` — каталог с `program.tar` и `controller.tar`,
`old` — четыре исходных APK Nikki и движка с их индексом, `new` — три APK
WellBoard и указанный выше `flock`. Это разные закрытые каталоги `/root/wb-*`.
Две суммы SHA256 берутся из проверенной описи исходного ПО. Общие аргументы
для `migrate-manual-install-preflight`, `migrate-manual-trial` и `migrate-manual-install`:

```text
<backup_id> <backup> <program_sha256> <controller_sha256> <old> <new>
```

Для `trial` добавьте `<gatewayIPv4> --confirm-temporary-switch=<backup_id>`,
для `install` — `<gatewayIPv4> --confirm-permanent-switch=<backup_id>`.
Команда `migrate-manual-return-installed <backup_id> <gatewayIPv4> --confirm-return-to-nikki=<backup_id>`
запускает возврат с активной неизменённой первой ревизии. Проверьте совпадение
`backup_id`, `return_verified=true` и работу прежних служб.

Если связь прервалась, проверьте состояние служб и журнал в
`/root/wb-recovery/control`. Дождитесь завершения уже запущенного восстановления.

- Если остался `stopping.json`, замена APK ещё не началась и обе прежние службы
  уже работают, проверьте `migrate-manual-inspect-stop <backup_id>`. Для конфигурации
  с локальной панелью на `127.0.0.1:8090`, автоматической группой, сохранённым
  выбором маршрута и правилами GeoIP предусмотрена дополнительная проверка:
  `migrate-manual-check-stopped-return <backup_id> <gatewayIPv4> --geoip-sha256=<sha256>`.
  Возьмите SHA256 из независимо проверенной копии той же базы GeoIP.
  При `paths_verified=true` и `closed=false` можно подтвердить уже состоявшийся
  возврат командой `migrate-manual-confirm-stopped-return` с теми же аргументами
  и последним параметром `--confirm-restored-services=<backup_id>`.
  Она заново проверяет исходное состояние и обе сети. Для закрытия нужны
  `closed=true` и `return_verified=true`. При отказе сохраните журнал и архивы.
- При `checking.json` выполните `migrate-manual-confirm-return <backup_id> <gatewayIPv4>`.
  Команда проверит доступ в интернет с роутера и из LAN и закроет журнал при успехе.
- Если роутер перезагрузился **во время подтверждённого возврата** после снятия
  `S99wellboard-core`, восстановите тестовый LAN-клиент. При сохранённых пакетах и
  неизменённой первой ревизии повторите `migrate-manual-return-installed` с теми же
  аргументами и подтверждением. Recovery сверит запись о начале возврата, журнал,
  файлы, состояние служб и сетевую защиту. Не удаляйте метки и ссылки вручную.
- При `return_unverified` или `return_state_uncertain` сохраните архивы и журнал.
  Перед дальнейшими действиями через независимый канал проверьте, какие службы
  работают и на каком шаге остановился возврат.

### Установка готового комплекта без Nikki

1. Поместите три APK (`wellboard`, `wellboard-core`, `luci-app-wellboard`)
   и скрипт установки одной ревизии в закрытый каталог на роутере.
   Используйте только доверенный источник: APK не подписаны, а контрольные
   суммы внутри скрипта не подтверждают происхождение самого скрипта.
2. Установите зависимости заранее. Установщик не скачивает их из сети.
   В частности, нужен пакет `flock`, а не только одноимённая команда BusyBox.
   При обновлении сначала выключите WellBoard в LuCI.
3. В этом каталоге от имени `root` запустите проверку:

```sh
sh ./install-wellboard-1.0.5-r133-aarch64_cortex-a53.sh --check
```

Проверка не устанавливает пакеты. Она сверяет архитектуру, версии и
контрольные суммы, проверяет остановку WellBoard, зависимости, поддержку
nftables/TProxy и свободное место на общем корневом разделе. К распакованному
размеру добавляются 4 КиБ на элемент и 8 МиБ запаса. Место прежней версии
не вычитается. Проверка не резервирует свободное место и не гарантирует откат.

Только если проверка прошла, запустите установку:

```sh
sh ./install-wellboard-1.0.5-r133-aarch64_cortex-a53.sh --install
```

Скрипт повторяет проверки и устанавливает три пакета одной командой `apk`.
Регистрация служб в автозагрузке не включает перехват трафика.

### Сборка из исходников

Запускайте команды из корня проекта с установленными зависимостями сборки.
Если `make verify-versions` сообщает об ошибке, остановитесь. В частности,
устаревший `build-matrix.yml` с фиксированной версией `0.1.0` несовместим
с этой сборкой: версия должна браться из файла `VERSION`.

```sh
set -eu
arch=aarch64_cortex-a53
make verify-versions
./scripts/cross-compile.sh "$arch"
for pkg in wellboard-core wellboard luci-app-wellboard; do
  scripts/package-apk.sh "$pkg" "$(cat VERSION)" 133 "$arch" ".build/$pkg-$arch" ".build/profile-$arch"
done
```

После упаковки в `dist/` появятся три APK и скрипт установки.

### Настройка после установки

Автоперехват выключен. До включения `wellboard.main.enabled` нужны
`/etc/wellboard/network.json` (план начальной защиты v1, см. `openwrt/tests/plan.json`),
`network-site.json` (те же порты и топология, bypass как словарь ID → MAC),
`baseline.json` (проверенный оператором профиль v0) и его локальные источники.
Не копируйте тестовую топологию на роутер. `port` — TProxy TCP/UDP,
необязательный `redirect` переводит TCP на отдельный порт NAT; `dns=0`
выключает выделенный DNS, иначе TCP/UDP 53 поступают в DNS ядра.
При `wellboard.core.profile` вместо менеджера работает совместимый режим
локального YAML (`/etc/wellboard/yaml/ИМЯ.yaml`, без расширения в UCI).
Управление v0 — rpcd `wellboard`, не HTTP-панель. Требуется локальный `/ubus`.

## Архивное описание версии 1.x (не инструкция для форка)


**WellBoard** — веб-панель управления VPN-подписками для OpenWrt-роутеров.
Приложение собирает несколько подписок (Remnawave и совместимые бэкенды) и
ручные прокси-серверы в единый пул, даёт понятный веб-интерфейс для гибкой
маршрутизации (сайты, категории, устройства домашней сети — разные серверы
одновременно), отправляет HWID-заголовки для подписок с лимитом устройств,
показывает квоты и сроки, встраивает metacubexd для мониторинга и управляет
профилем mihomo через nikki (транспорт, TUN, DNS остаются на стороне nikki).
Пользователи — сам владелец роутера, семья и друзья без технического
бэкграунда; в v1 один уровень доступа (админ).

## WellBoard Client — [версия сборки](VERSION)

Полный стек реализован: бэкенд + SPA, apply/rollback с автооткатом,
мониторинг, пакетирование для OpenWrt, аудит безопасности
(`docs/AUDIT-phase7.md`), экспорт/импорт состояния.

Лицензионный вопрос из-за
импорта `mihomo` (GPL-3.0) закрыт решением владельца от 20.09.2026:
WellBoard лицензируется под **GPL-3.0** (см. секцию
[License](#license)).

## Возможности

- **Подписки и серверы (FR-1, FR-3):** несколько подписок
  одновременно, единый пул серверов, ручное добавление вставкой
  share-ссылок (`vless://`, `trojan://`, `ss://`, `vmess://`,
  `hysteria2://`, `tuic://`), автообновление по расписанию, квоты и
  срок действия.
- **HWID (FR-2):** генерация по стандарту Remnawave/Happ
  (SHA256(MAC + salt)), отправка заголовков с каждым запросом
  подписки, статусы лимита устройств, регенерация. Переживает
  sysupgrade (`/lib/upgrade/keep.d/wellboard`).
- **Маршрутизация (FR-4):** правила по доменам/категориям
  (geosite/geoip)/IP/портам и **устройствам LAN**; группы серверов;
  политика по умолчанию; шаблоны в один клик (FR-5) — «Реклама и
  трекеры», «Стриминги», «AI-сервисы», «Мессенджеры» и др.
- **Применение с защитой (FR-6):** изменение → «Применить» →
  валидация `mihomo -t` → перезапуск nikki → health-check →
  **автоматический откат**, если что-то не поднялось. История 5
  профилей, кнопка «Откатить».
- **Экспорт/импорт (FR-6.5):** состояние в JSON (HWID не
  экспортируется), перенос между роутерами.
- **Мониторинг (FR-8):** metacubexd встроен (прокси к mihomo API),
  живые соединения, задержки, диагностика, логи (FR-9).
- **UI:** SPA (Vue 3), RU/EN, удобен на телефоне.

## Скриншоты

> **TODO (владелец/релиз):** сделать снимки экранов на BPI-R4 и
> положить в `docs/screenshots/`. Структура секции:
>
> | Экран | Что показывает | Файл |
> |---|---|---|
> | Дашборд | статус VPN, подписки, квоты, активные маршруты | `docs/screenshots/dashboard.png` |
> | Шаблоны | каталог шаблонов маршрутов, применение в один клик | `docs/screenshots/templates.png` |
> | Маршруты | список правил, условия, цели, порядок | `docs/screenshots/routes.png` |
> | Устройства | LAN-устройства, фиксированные IP | `docs/screenshots/devices.png` |
> | Мониторинг | metacubexd: соединения, задержки | `docs/screenshots/monitoring.png` |
> | Применение | apply/rollback, история профилей | `docs/screenshots/apply.png` |

## Установка

Установка на OpenWrt (.ipk/.apk, зависимости, UCI, автозапуск) — см.
**[docs/INSTALL.md](docs/INSTALL.md)**.

Сборка из исходников:

```sh
make build   # docker: golang:1.23-alpine, CGO disabled
make test    # юнит-тесты
make lint
make verify-versions  # источник версии для OpenWrt и CI
make cross            # .build/{wellboard,profile,wellboard-core}-<arch>
make manifest         # вся матрица + dist/manifest.json (Python 3)
./scripts/cross-compile.sh aarch64_cortex-a53 x86_64  # выборочно
./wellboard version
```

Manager запускается командой `wellboard serve` на Unix-сокете `/var/run/wellboard/manager.sock`.
Для упаковки поместите три файла одной архитектуры без суффиксов в `packaging/openwrt/prebuilt/`.
Старые настройки HTTP и LuCI ниже относятся к прежнему демону, не к Manager.

## Конфигурация прежнего демона

- Порт: UCI `wellboard.main.port` (env `WELLBOARD_PORT`), дефолт 8090.
- Адрес: UCI `wellboard.main.bind` (IP / имя интерфейса / пусто);
  по умолчанию — **только LAN** (`br-lan`), NFR-2.1.
- Каталог состояния: `/etc/wellboard` (0700), `/etc/config/wellboard`.

## Совместимость

OpenWrt 23.05 / 24.10 / snapshot; mihomo v1.19.31; nikki main
2026-09-18 — детали и пакетные зависимости:
**[docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)**.

## Приёмка у владельца

Ручной чек-лист сценария «семья» на BPI-R4:
**[docs/MANUAL_TEST.md](docs/MANUAL_TEST.md)** (status: pending).

## Repository layout

```
cmd/wellboard-v0/ Manager (serve, version, CLI)
internal/profilecmd/ profile compiler
cmd/profile-helper/ standalone compiler entry point
core/             WellBoard Core
internal/api/     HTTP handlers: REST CRUD, apply/rollback, export/import, monitoring
internal/generator/  state → mihomo profile YAML (rule injection guarded)
internal/nikki/   nikki adapter (UCI/procd) + dry-run dev adapter
internal/store/   atomic state.json persistence (0600/0700 in prod)
web/              embedded SPA (Vue 3)
templates/        route templates + local rule-provider payloads
packaging/openwrt/  buildroot-style package, procd init, UCI, keep.d, luci-app
docs/             TZ, DECISIONS (per-phase), AUDIT, INSTALL, COMPATIBILITY, MANUAL_TEST
test/e2e/         e2e with real mihomo (-tags e2e)
```

## Security

Аудит Фазы 7 (права файлов, LAN-only, лимиты входа, санитизация YAML,
auth/CSRF статус): **[docs/AUDIT-phase7.md](docs/AUDIT-phase7.md)**.
Важно: аутентификация в dev-контуре отсутствует (план — ubus session
login, `docs/DECISIONS-phase7.md` D31); UI слушает только LAN по
умолчанию — не выставляйте `bind=''` (все интерфейсы) без firewall и
auth.

## License

**GPL-3.0** — см. [LICENSE](LICENSE) (полный текст).

WellBoard лицензируется под GNU General Public License v3.0 — это
прямое следствие зависимости: проект импортирует
`github.com/metacubex/mihomo` (GPL-3.0) в `internal/convert`
(парсер share-ссылок, см. `docs/DECISIONS.md` RK5/C6). Собственный
код WellBoard распространяется на условиях GPL-3.0; mihomo остаётся
под своей лицензией и не перевключается. Встраивающие WellBoard в
свои продукты обязаны предоставлять исходники (GPL-3.0, разделы 4-6) —
норма OpenWrt-мира (nikki, пакеты OpenWrt).

Решение владельца от 20.09.2026: продукт открытый, закрытых версий не
планируется. Прежний план лицензирования из Q8 ТЗ этим решением заменён
на GPL-3.0.
