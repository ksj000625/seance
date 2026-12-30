<h1>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/logo-dark.svg">
  <img src="docs/images/logo.svg" alt="seance" width="300">
</picture>
</h1>

[English](README.md) · 한국어

seance는 macOS용 CLI로, [Claude Code](https://docs.anthropic.com/en/docs/claude-code)와 [Codex CLI](https://github.com/openai/codex) 세션을 백업하고, 두 도구의 세션을 한곳에서 검색하게 해 주며, 삭제된 세션도 되살려 하던 곳에서 이어 갈 수 있게 해 줍니다.

## 왜 필요한가

코딩 에이전트와 나눈 대화에는 나중에 다시 찾게 될 결정, 시행착오, 맥락이 담겨 있습니다. 두 도구 모두 이 대화를 로컬 파일로 저장하고, 두 도구 모두 그 파일을 지웁니다.

- **Claude Code**는 세션 파일을 마지막으로 바뀐 지 30일이 지나면 자동으로 지웁니다(`cleanupPeriodDays` 설정, 기본값 30).
- **Codex CLI**는 `codex delete`로 세션을 영구히 지웁니다.

파일이 사라지면 `claude --resume`과 `codex resume`은 그 세션을 더는 찾지 못합니다. seance는 그전에 사본을 남겨 둡니다.

## 하는 일

- **백업.** 5분마다 새로 생기거나 바뀐 세션 파일을 바이트 그대로 복사합니다. 따로 실행할 필요가 없고, 백업은 원본보다 최대 5분 늦습니다.
- **찾기.** 두 도구의 세션을 프로젝트별 목록 하나로 모아 보고, 한 번에 전문 검색합니다. 터미널과 로컬 웹 UI 모두 됩니다.
- **이어 가기.** 어떤 세션이든 정확한 `cd … && claude --resume …` / `codex resume …` 명령을 실행하거나 출력합니다.
- **복원.** 삭제된 세션을 원래 경로에 되돌려 놓아, 도구가 다시 이어 갈 수 있게 합니다.

## 설치

macOS 13 이상(Apple silicon, Intel)에서 동작합니다. 새 임시 폴더에 최신 릴리스를 내려받아 설치 스크립트를 실행합니다.

```sh
cd "$(mktemp -d)"
curl -fsSLO https://github.com/ksj000625/seance/releases/latest/download/seance-macos.tar.gz
tar xzf seance-macos.tar.gz
./seance/install.sh     # 이 Mac에 맞는 바이너리를 ~/.local/bin/seance로 복사하고 `seance install` 실행
seance doctor           # 모든 줄에 ✓가 떠야 정상
```

압축 파일 안에는 바이너리 두 개와 `install.sh`가 든 `seance/` 폴더가 있습니다. 업데이트할 때도 같은 명령을 다시 실행하면 됩니다. 이때 처음 설치할 때와 같은 `CLAUDE_CONFIG_DIR`, `CODEX_HOME` 설정의 셸에서 실행하세요. 설치 전에 내려받은 파일을 확인하려면 `curl`로 압축 파일을 받은 뒤 `curl -fsSLO https://github.com/ksj000625/seance/releases/latest/download/SHA256SUMS && shasum -a 256 -c SHA256SUMS`를 실행하세요. 소스에서 직접 빌드하려면 [개발](#개발)을 보세요.

`seance install`은 `config.json`을 쓰고, launchd 작업 `local.seance.sync`를 등록하고, 첫 sync를 실행합니다. `~/.local/bin`이 `PATH`에 없으면 설치 스크립트가 추가할 줄을 알려 줍니다. 설치할 때 Claude Code와 Codex가 MCP로 지난 세션을 검색해도 되는지도 묻습니다. `--no-mcp`를 주면 묻지 않습니다(`./seance/install.sh --no-mcp`도 됩니다). 스크립트나 에이전트의 셸처럼 터미널이 아닌 곳에서 실행하면 묻지도 등록하지도 않고, 찾은 도구마다 직접 실행할 명령을 출력합니다.

**Gatekeeper.** 다른 사람이 빌드한 바이너리를 브라우저 등으로 내려받으면 격리(quarantine) 표시가 붙습니다. `install.sh`는 설치하는 사본에서 이 표시를 지웁니다. 그래도 macOS가 개발자를 확인할 수 없다며 열지 않으면, 시스템 설정 → 개인정보 보호 및 보안에서 **그래도 열기**를 누르거나 `xattr -d com.apple.quarantine ~/.local/bin/seance`를 실행하세요.

## 동작 방식

![seance sync가 세션 파일을 backups/로 복사하고 state.db로 인덱싱하며, seance restore가 백업을 비어 있는 원래 경로에 되돌리는 흐름](docs/images/how-it-works.ko.svg)

1. **동기화(sync).** launchd 작업이 5분마다, 그리고 로그인할 때 `seance sync`를 실행합니다. 세션 폴더를 훑어서, 길어지기만 한 파일은 새로 붙은 바이트만 덧붙이고, 다른 식으로 바뀐 파일은 통째로 새로 복사합니다. 바뀐 것이 없으면 1초도 걸리지 않습니다.
2. **인덱싱.** 바뀐 백업만 파싱해 SQLite 전문 검색 인덱스에 넣습니다. 인덱스는 언제든 버려도 됩니다. `seance reindex`가 백업에서 다시 만듭니다.
3. **사용.** `list`와 `search`는 인덱스를 읽고, `show`와 웹 UI는 인덱스에 더해 대화 내용을 백업에서 직접 읽습니다. `restore`는 백업을 원래 위치로 복사해 되돌립니다.

상주하는 데몬은 없습니다. sync는 매번 시작해서 일을 마치고 끝납니다.

### 삭제된 세션이 되살아나는 과정

![세션이 사용되다가 삭제되고, seance로 복원된 뒤 다시 이어지는 과정](docs/images/session-lifecycle.ko.svg)

## 안전 보장

seance는 버그가 나더라도 백업 한 번을 놓치는 데서 그치고, 데이터를 잃지는 않도록 설계되어 있습니다.

- **seance는 에이전트 도구 폴더를 직접 고치지 않습니다.** `~/.claude`와 `~/.codex` 아래의 어떤 것도 고치거나 지우지 않습니다. 예외는 두 가지입니다. `seance restore`는 파일이 없는 경로에만 씁니다. `seance install`은 동의를 받은 뒤 설치된 도구에 한해 `claude mcp add`와 `codex mcp add`를 실행하고(예전 seance 항목은 먼저 지웁니다), `seance uninstall`은 두 도구의 `mcp remove`를 실행합니다. 설정 파일(`~/.claude.json`, `~/.codex/config.toml`)은 각 도구가 직접 고치며, seance가 그 파일을 열지는 않습니다.
- **복원은 덮어쓰지 않습니다.** 대상 경로에 이미 파일이 있으면 그 파일은 건너뜁니다.
- **백업을 자르거나 덮어쓰지 않습니다.** 세션 파일이 줄어들거나 다시 쓰이면, 이전 백업은 새 사본 옆에 `*.prev-<time>`으로 남습니다. 이전 버전은 자동으로 지우지 않습니다.
- **망가진 세션 파일이 있어도 백업은 멈추지 않습니다.** 복사는 바이트 그대로 하고, 파싱은 별도 단계라서 실패해도 검색에만 영향이 갑니다.
- **한동안 바뀌지 않은 백업은 지우지 않고 압축합니다.** 7일 동안 바뀌지 않은 백업은 `.gz`로 저장합니다. `.gz`가 원본과 똑같이 풀리는지 확인한 다음에야 압축 전 사본을 지웁니다.
- **웹 UI는 이 컴퓨터에서만 열립니다.** `127.0.0.1`에서 임의의 포트로 열리고, 실행할 때마다 새로 만드는 임의 토큰이 있어야 접속됩니다.

## 사용법

설치가 끝나면 백업은 알아서 돌아갑니다. 실제로 쓰면 이런 모습입니다(id와 경로는 예시이고, 출력은 프로그램이 내는 그대로 영어입니다).

```console
$ seance list --deleted
3f9a1c2e  claude  2026-10-03  ⚠deleted  Payment integration  /Users/me/app

$ seance search backoff
3f9a1c2e  claude  2026-10-03  ⚠deleted  Payment integration  /Users/me/app
    …al [backoff] so …

$ seance restore 3f9a1c2e
restored /Users/me/.claude/projects/-Users-me-app/3f9a1c2e-5b7d-4e21-9c0a-8d6f1e2b4a90.jsonl
resume with:
cd '/Users/me/app' && claude --resume 3f9a1c2e-5b7d-4e21-9c0a-8d6f1e2b4a90
```

`search`는 검색어를 한 구절 그대로 찾고, 찾은 부분을 대괄호로 감싼 짧은 발췌를 보여 줍니다.

브라우저가 편하다면 `seance ui`를 실행하세요. 프로젝트 트리, 검색, 대화 내용, resume 명령 복사 버튼, 그리고 삭제된 세션에는 Restore 버튼이 있는 로컬 페이지가 열립니다.

## Claude Code·Codex에서 쓰기

설치할 때 동의하면 `seance install`이 `seance mcp`를 Claude Code와 Codex에 MCP 서버로 등록합니다. 이 서버는 읽기 전용 도구 세 개(`search_sessions`, `list_sessions`, `read_session`)를 제공하며, 이전 작업을 언급하면 에이전트가 알아서 호출합니다. 예를 들면 이렇게 물어보면 됩니다.

> 지난주 결제 세션에서 재시도를 어떻게 하기로 했더라?

긴 세션에서는 에이전트가 검색한 구절이 나온 곳으로 바로 갈 수 있습니다. 도구는 등록 이후에 시작한 세션부터 나타나며, 이미 열려 있는 세션에는 나타나지 않습니다. `seance uninstall`을 실행하면 등록이 지워집니다. 이 도구들은 백업에 있는 모든 세션을 읽습니다. 어느 프로젝트의 세션이든, 지운 세션이든, 대화에 붙여넣은 키 같은 내용까지 읽습니다. 에이전트가 읽은 내용은 그 에이전트의 모델 제공자에게 전달되므로, Codex 세션에서는 Claude Code 대화가 OpenAI로, 반대로 Claude Code 세션에서는 Codex 대화가 Anthropic으로 갈 수 있습니다. 예전 대화에는 에이전트를 조종하려고 쓴 글이 섞여 있을 수 있고, 그 글도 나머지 내용과 함께 에이전트에게 전달됩니다.

## 명령

```
seance install [--no-mcp] 원본 세션 경로 확정 → config.json, LaunchAgent 설치·로드, 첫 sync
seance uninstall          LaunchAgent와 MCP 등록 제거 (백업은 남음)
seance sync               훑기 → 백업 → 인덱싱 (launchd가 실행하는 것)
seance list [--project <path>] [--deleted] [--harness claude|codex] [--subagents]
seance search <query>
seance show <key>         대화 내용 출력 (user/assistant 텍스트, 시간순)
seance resume <key>       세션 이어 가기 (도구를 실행하고, 못 하면 명령을 출력)
seance restore <key>      삭제된 세션을 원래 경로로 복원 (덮어쓰지 않음)
seance mcp                stdio MCP 서버 (Claude Code·Codex가 시작)
seance ui                 127.0.0.1의 임의 포트와 토큰으로 로컬 웹 UI 실행; Ctrl-C로 종료
seance reindex            백업에서 검색 인덱스를 다시 만듦
seance version            버전 출력
seance doctor             경로, 권한, launchd 상태, 마지막 sync, 백업 크기, MCP 등록, codex drift(Codex가 대화를 세션 파일 밖에 저장하는지) 점검
```

`<key>`에는 git 커밋 해시처럼 세션 id의 앞 8자 이상을 쓰면 됩니다. 앞부분이 여러 세션과 겹치면 후보를 보여 줍니다.

Claude 서브에이전트 세션은 혼자 이어 갈 수 없어서, 서브에이전트에 `resume`이나 `restore`를 쓰면 부모 세션을 대상으로 동작합니다.

## 데이터

seance가 보관하는 모든 것은 `~/Library/Application Support/seance/`에 있습니다.

```
backups/claude/, backups/codex/   바이트 그대로 사본 (한동안 안 바뀌면 .gz); 이전 버전은 *.prev-<time>
state.db                          검색 인덱스 (`seance reindex`로 다시 만들 수 있음)
config.json                       원본 세션 경로
last_sync.json, logs/sync.log     마지막 sync 보고와 로그
```

`config.json`에는 Claude Code 폴더와 Codex 폴더가 하나씩 적힙니다. 기본은 `~/.claude/projects`와 `~/.codex`이고, `seance install`을 실행한 셸에 `CLAUDE_CONFIG_DIR`나 `CODEX_HOME`이 있으면 `$CLAUDE_CONFIG_DIR/projects`와 `$CODEX_HOME`입니다. 다른 폴더의 세션은 백업되지 않습니다. `seance install`은 두 폴더를 출력하고, 다시 실행했을 때 폴더가 바뀌면 경고합니다.

백업은 늘어나기만 합니다. seance는 백업을 정리하지 않으므로 모든 세션과 이전 버전이 계속 남습니다.

키를 붙여넣은 세션처럼 세션 하나를 검색·웹 UI·MCP에서 없애려면 다음 순서로 하세요.

1. 원본을 지웁니다. 그러지 않으면 다음 sync가 다시 복사합니다. Claude Code는 `~/.claude/projects` 아래 해당 프로젝트 폴더에서 `<세션 id>.jsonl`과 같은 이름의 폴더(서브에이전트 세션)를 지웁니다. Codex는 `codex delete <세션 id>`를 실행합니다.
2. `backups/claude/`나 `backups/codex/`에서 이름에 그 세션 id가 들어간 파일을 `.gz`와 `*.prev-*` 사본까지 모두 지우고, Claude Code는 같은 이름의 폴더도 지웁니다.
3. `seance ui`가 열려 있으면 닫고 `seance reindex`를 실행합니다. `state.db`를 다시 만들고 파일을 새로 쓰므로 내용이 그 안에 남지 않습니다. 지우는 동안 sync가 돌았을 수 있으니, 끝나면 `backups/`를 한 번 더 확인하고, 다시 생긴 파일이 있으면 지운 뒤 `seance reindex`를 한 번 더 실행하세요.

다른 곳의 사본은 남습니다. Codex 서브에이전트 세션은 자기 id가 따로 있고, MCP로 이 세션을 읽은 다른 세션은 읽은 내용을 자기 대화 기록에 갖고 있습니다.

## 제거

```sh
seance uninstall                                     # launchd 작업을 멈추고 MCP 등록을 지움; 백업은 남음
rm ~/.local/bin/seance
rm -rf ~/Library/Application\ Support/seance          # 모든 백업까지 지우고 싶을 때만
```

## 개발

외부 의존성은 `modernc.org/sqlite`(순수 Go, cgo 없음) 하나뿐입니다.

```sh
./scripts/check.sh               # CI와 같은 전체 검사
go build -o seance ./cmd/seance
```

소스에서 빌드해 설치하려면(Go 1.27.3 이상):

```sh
git clone https://github.com/ksj000625/seance.git
cd seance
./scripts/build.sh      # dist/seance-darwin-arm64, dist/seance-darwin-amd64를 빌드하고 dist/seance-macos.tar.gz로 묶음
./dist/install.sh
```

`v0.1.0` 같은 태그를 push하면 `release` workflow가 압축 파일을 빌드해 GitHub 릴리스로 올립니다.

```
cmd/seance/        CLI 진입점, 하위 명령
internal/source/   백업 대상 (원본 파일은 읽기 전용)
internal/backup/   증분 복사 + 이전 버전 보존 (parse나 index에 의존하면 안 됨)
internal/parse/    Claude·Codex 세션 파일을 형식이 조금 어긋나도 읽어 내는 파서
internal/index/    state.db 검색 인덱스 (백업에서 다시 만들 수 있음)
internal/restore/  resume 명령, 삭제된 세션 복원 (빈 경로에만 씀)
internal/web/      로컬 웹 UI (127.0.0.1 + 토큰)
```

의존 방향은 `arch_test.go`가 강제합니다.

설계와 기여 문서는 영어로만 작성되어 있습니다.

- 설계: [docs/2026-11-17-session-backup-design.md](docs/2026-11-17-session-backup-design.md)
- 조사: [docs/2026-11-17-session-backup-draft-v2.md](docs/2026-11-17-session-backup-draft-v2.md) · 측정: [docs/measurements.md](docs/measurements.md)
- 기여: [CONTRIBUTING.md](CONTRIBUTING.md) · 코딩 규약: [docs/coding-conventions.md](docs/coding-conventions.md)
- 구현 계획: [docs/superpowers/plans/2026-11-17-session-backup.md](docs/superpowers/plans/2026-11-17-session-backup.md)

## 라이선스

[MIT](LICENSE)
