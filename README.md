# AI Workflow

Экспериментальный фреймворк на Go для выполнения задач по стадиям с проверкой артефактов перед продолжением работы. Модель разделена на `internal/domain/workflow` (описание процесса), `internal/domain/run` (попытки и проверки), `internal/domain/artifact` (артефакты) и `internal/domain/identity` (идентификаторы). Правила модели описаны в [docs/domain.md](docs/domain.md), актуальный план — в [docs/agent-execution-implementation.md](docs/agent-execution-implementation.md).

```sh
go test ./...
go build -o /tmp/ai-workflow ./cmd/workflow
```

## Пример запуска

Для работы нужен настроенный Codex CLI. Пример `release-notes` последовательно создаёт черновик заметки и редактирует его; выход первой стадии становится входом второй. Временные рабочие каталоги создаются в указанном родительском каталоге, который должен существовать:

```sh
mkdir -p /tmp/ai-workflow-workspaces
/tmp/ai-workflow run \
  -state-dir /tmp/ai-workflow-release-run \
  -workflow examples/release-notes/workflow.yaml \
  -input changes=examples/release-notes/changes.md \
  -binding workspace_root=/tmp/ai-workflow-workspaces \
  -wait 30s
```

Для новой задачи используйте новую папку состояния. В `state.json` находятся состояние запуска, стадии и артефакты. Вызов `run` продолжает сохранённое выполнение. Если агент задал вопрос и ответ не поступил за время `-wait`, выполнение приостанавливается; `-wait 0s` выполняет начальную проверку и сразу возвращает управление. Зарегистрируйте ответ по ID вопроса из `state.json` и повторите вызов `run` с теми же bindings:

```sh
/tmp/ai-workflow answer -state-dir /tmp/ai-workflow-release-run -request-id ID -text 'Ответ'
/tmp/ai-workflow run -state-dir /tmp/ai-workflow-release-run \
  -binding workspace_root=/tmp/ai-workflow-workspaces
```

Для продолжения нужен тот же локальный каталог истории Codex. Прерванный вызов инструмента нельзя восстановить как прежний RPC: ответ передаётся в продолженный thread новым ходом. После остановки посреди хода агент получает прежний диалог и рабочие файлы, поэтому последнее незавершённое действие может повториться. После записи ответа в транспорт его обработка провайдером не подтверждена: при сбое ответ может повториться. Гарантия exactly-once отсутствует.

## Конфигурация стадии

`prompt` задаёт инструкцию агенту, `input_directory` — относительный путь к входным данным внутри workspace (по умолчанию `.stage_input`). Для каждой попытки создаётся собственный каталог `<input_directory>/<attempt_id>/`, а его JSON-манифест `manifest.json` перечисляет входные артефакты, результаты предыдущей попытки, результаты проверок и пути выходов; промпт содержит путь к нему. `output_paths` отображает порт на относительный путь или файловый шаблон. При нескольких совпадениях выбирается первый в лексикографическом порядке; отсутствие совпадения и невалидный JSON вызывают ошибку. Если путь не указан, используется `outputs/<порт>.<тип>`.

`workspace` определяет способ подготовки каталога. Пути в определении — имена runtime bindings, значения которых передаются повторяемым флагом `-binding имя=путь`. Относительные значения разрешаются от каталога запуска команды, а не от YAML-файла. Поддерживаются:

```yaml
# Существующий каталог: -binding project=/path/to/project
workspace: {type: existing, path: project}

# Отдельный каталог: -binding scratch=/path/to/existing/parent
workspace: {type: temporary, path: scratch, template: "{stage_id}-{attempt_id}"}

# Git worktree: -binding worktrees=/path/to/parent -binding source=/path/to/repo
workspace: {type: git_worktree, path: worktrees, repository: source, template: "{attempt_id}"}
```

Шаблон имени поддерживает `{run_id}`, `{stage_id}` и `{attempt_id}` и должен давать безопасный относительный путь; по умолчанию используется `{attempt_id}`. При отсутствии `workspace` используется каталог попытки в папке состояния. Продолжение попытки открывает сохранённый workspace; следующая попытка использует предыдущий. Сбой между созданием temporary-каталога или worktree и записью маркера, а также до сохранения baseline для diff требует ручного разрешения: повторный запуск выдаст явную ошибку. Сохранённые запуски старого формата не мигрируются.

Артефакт типа `diff` хранит ссылку на workspace и исходный commit `HEAD`. При чтении изменения вычисляются относительно этого commit: включаются изменения отслеживаемых файлов до и после старта, изменения в индексе и последующие коммиты, но не новые неотслеживаемые файлы. Это ссылка на текущее состояние workspace, а не неизменяемый снимок: для чтения необходимы сохранённый каталог и исходный commit. Наличие `HEAD` проверяется до запуска агента; чистое рабочее дерево не требуется.

CLI поддерживает командные, человеческие и агентные гейты. Независимые гейты выполняются параллельной волной, а `depends_on` задаёт порядок между волнами. В `state.json` перечислены открытые вопросы в `gate_questions`; их может быть несколько. Для человеческого гейта передайте решение в JSON, затем продолжите запуск:

```sh
/tmp/ai-workflow answer -state-dir /tmp/ai-workflow-release-run \
  -request-id ID -text '{"decision":"approve","comment":"Проверено"}'
/tmp/ai-workflow run -state-dir /tmp/ai-workflow-release-run \
  -binding workspace_root=/tmp/ai-workflow-workspaces
```

Допустимые решения — `approve` и `reject`. На вопросы агента, в том числе агента ревью, отвечают обычным текстом. Ошибочные или прерванные проверки требуют явного повтора: укажите ID стадии и один или несколько ID гейтов, затем снова вызовите `run`:

```sh
/tmp/ai-workflow retry-gates -state-dir /tmp/ai-workflow-release-run \
  -stage STAGE_ID -gate GATE_ID
/tmp/ai-workflow run -state-dir /tmp/ai-workflow-release-run \
  -binding workspace_root=/tmp/ai-workflow-workspaces
```

Флаг `-gate` можно повторять. Повтор команды может снова выполнить её побочные действия. Внешняя обёртка `ai-workflow-control` может отображать состояние и управлять локальным запуском; используйте один экземпляр на каталог состояния.

Исполнение стадии координируется `StagesExecutionService`: локальный `WorkspaceManager` подготавливает рабочий каталог и артефакты, а `internal/app/agentstage.AgentStageExecutor` формирует запрос и запускает агентную сессию. CLI связывает исполнитель с Codex и локальным хранилищем сессий.
