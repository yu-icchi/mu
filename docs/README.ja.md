# mu

[English](../README.md) | 日本語

> この文書は英語版の [README](../README.md) を翻訳したものです。内容に違いがある場合は、英語版が正しいものとします。

GitHub Actions だけで動く、Terraform のプルリクエスト自動化ツールです。

mu は、プルリクエストが作成されると Terraform の変更を plan し、結果をコメントに投稿します。誰かが `mu apply` とコメントすると、その plan をそのまま適用します。サーバーを用意する必要はありません。plan やロックの状態は、GitHub 自体（Actions のアーティファクト、ラベル、コメント、コミットステータス）に保存されます。

- [特徴](#特徴)
- [仕組み](#仕組み)
- [クイックスタート](#クイックスタート)
- [ワークフロー](#ワークフロー)
- [設定ファイル](#設定ファイル)
- [コマンド](#コマンド)
- [ロック](#ロック)
- [結果の表示](#結果の表示)
- [アクションの入力と出力](#アクションの入力と出力)
- [plan ファイルの暗号化](#plan-ファイルの暗号化)
- [機密情報のマスク](#機密情報のマスク)
- [セキュリティ](#セキュリティ)
- [制限事項](#制限事項)
- [トラブルシューティング](#トラブルシューティング)
- [開発](#開発)

## 特徴

- **自動 plan**: プルリクエストが作成または更新されるたびに、ファイルが変更されたプロジェクトで `terraform plan` を実行します。
- **コメントコマンド**: プルリクエストのコメントから `mu plan`、`mu apply`、`mu unlock`、`mu import`、`mu state rm`、`mu help` を実行できます。実行できるのは、リポジトリへの書き込み権限を持つ人です。
- **レビューした内容をそのまま適用**: plan ファイルを Actions のアーティファクトとして保存します。`mu apply` は plan をやり直さず、そのファイルを適用します。適用するのは、プルリクエストの最新コミットの plan だけで、ベースブランチの更新によって古くなった plan は適用しません。
- **プロジェクトのロック**: あるプルリクエストがプロジェクトをロックしている間、ほかのプルリクエストはそのプロジェクトを plan も apply もできません。
- **読みやすい結果**: plan と apply の結果を、色付きの差分とともにコメントに投稿します。古い結果のコメントは最小化し、長い出力は複数のコメントに分割します。
- **コミットステータス**: プロジェクトとコマンドごとに設定します。Terraform のログ全体は、ジョブサマリーで確認できます。
- **apply 後のマージの強制**（任意）: ブランチ保護で `mu/apply` ステータスを必須にできます。マージを妨げているのがこのステータスだけなら、`mu apply` は実行できます。
- **承認の必須化**: `mu apply` に必要な承認数を、プロジェクトごとに設定できます。数えるのは、書き込み権限を持つ人が最新コミットに対して行った承認だけです。
- **plan ファイルの暗号化**（任意）: 環境変数で共有鍵を渡すと、plan ファイルを暗号化してからアーティファクトとしてアップロードします。
- **マスク**（任意）: 既知の機密情報やパターンを、コメント、ジョブサマリー、ログで `***` に置き換えます。
- **プロジェクトごとの Terraform バージョン**: 指定したバージョンを自動でインストールします。

## 仕組み

```
 プルリクエストの作成・更新
        │
        ▼
 自動 plan ──► plan をコメント + plan ファイルをアーティファクトに保存 + プロジェクトをロック
        │
        ▼
 plan をレビューし、「mu apply」とコメント
        │
        ▼
 保存済みの plan を適用 ──► 結果をコメントし、plan ファイルを削除
        │
        ▼
 プルリクエストのマージ・クローズ ──► ロックを解放し、残った plan ファイルを削除
```

1. プルリクエストが作成または再オープンされるか、新しいコミットが追加されると、mu は[設定ファイル](#設定ファイル)から、`plan.auto: true` で、かつ `plan.paths` が変更ファイルに一致するプロジェクトを探します。見つかった各プロジェクトで `terraform init` と `terraform plan` を実行します。
2. それぞれの plan をプルリクエストにコメントし、plan ファイルを Actions のアーティファクトとしてアップロードし、プロジェクトをこのプルリクエストでロックします。
3. `mu apply` とコメントすると、最新コミットの保存済み plan ファイルを適用します。成功すると、plan ファイルは削除されます。
4. プルリクエストがクローズされると（マージの有無にかかわらず）、mu はロックを解放し、残っている plan ファイルを削除します。

`mu plan` は、いつでもコメントから実行できます。`plan.auto` を設定していないプロジェクトを plan するときや、追加の変数を渡すときに使います。

## クイックスタート

1. 設定ファイルを追加します。例: `.github/mu.yaml`

   ```yaml
   version: 1
   projects:
     - name: production
       dir: terraform/production
       plan:
         auto: true
         paths:
           - "**/*.tf"
           - "**/*.tfvars"
           - ".terraform.lock.hcl"
   ```

2. 下のワークフローを `.github/workflows/mu.yaml` として追加し、ジョブがクラウドの認証情報を使えるようにします（[ワークフロー](#ワークフロー)を参照）。
3. 両方のファイルをマージしてから、`terraform/production` を変更するプルリクエストを作成します。mu が plan をコメントするので、適用するには `mu apply` とコメントします。

## ワークフロー

```yaml
name: mu
on:
  pull_request:
    types: ["opened", "synchronize", "reopened", "closed"]
  issue_comment:
    types: ["created"]

jobs:
  mu:
    name: terraform
    # プルリクエストのイベントと、信頼できるユーザーがプルリクエストに書いたコメントだけを対象にする（「セキュリティ」を参照）。
    if: >-
      github.event_name == 'pull_request' ||
      (github.event.issue.pull_request &&
       contains(fromJSON('["OWNER", "MEMBER", "COLLABORATOR"]'), github.event.comment.author_association))
    runs-on: ubuntu-latest
    timeout-minutes: 180
    permissions:
      contents: write
      pull-requests: write
      issues: write
      statuses: write # コミットステータス
      checks: read # `mu apply` の前に、マージを妨げている理由を調べる
      actions: write # plan のアーティファクトの検索、ダウンロード、削除（`mu plan` でも必要）
    steps:
      - name: "Checkout pull_request"
        if: github.event_name == 'pull_request'
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - name: "Checkout issue_comment"
        if: github.event.issue.pull_request
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          ref: refs/pull/${{ github.event.issue.number }}/merge

      # Terraform のプロバイダーと backend の認証情報は、ここで設定する。
      # 例: OIDC を使う（上の permissions に `id-token: write` を追加する）。

      - name: "mu"
        id: mu
        uses: yu-icchi/mu@v0
        with:
          config_path: .github/mu.yaml
```

補足:

- トリガーは両方とも必要です。`pull_request` は自動 plan とクローズ時のロック解放に、`issue_comment` はコメントコマンドに使います。ロックを解放するのは `closed` タイプのイベントです。
- コメントの場合は、上のように `refs/pull/<number>/merge` をチェックアウトしてください。指定しないと、`issue_comment` のワークフローはデフォルトブランチをチェックアウトします。チェックアウトしたコミットが、プルリクエストの最新コミットか、それをマージしたコミットでなければ、`mu plan` のコメントは失敗します（[`mu plan`](#mu-plan) を参照）。
- mu のステップは、対象外のイベント（mu のコマンドではないコメントなど）では何もしません。そのため、すべてのコメントでジョブを実行してもかまいません。
- `terraform.exec_path` を設定しない限り、Terraform は releases.hashicorp.com からダウンロードされます。
- 最新の `v0.x.y` リリースに追従するには `yu-icchi/mu@v0` を使います。固定するには、`yu-icchi/mu@v0.0.14` のような正確なタグか、コミット SHA を指定します。

## 設定ファイル

設定ファイルには、Terraform のプロジェクトを列挙します。プロジェクトとは、mu が Terraform を実行するディレクトリのことで、workspace も指定できます。

```yaml
version: 1
projects:
  - name: production
    dir: terraform/production
    workspace: default
    terraform:
      version: 1.9.8
      vars:
        - "environment=production"
      var_files:
        - production.tfvars
      backend_config:
        bucket: my-terraform-state
        key: production/terraform.tfstate
    plan:
      auto: true
      paths:
        - "**"
        - "!**/*.md"
    apply:
      require_approvals: 1
    lock_label_color: "d93f0b"

  - name: staging
    dir: terraform/staging
    terraform:
      backend_config_path: staging.backend.hcl
    plan:
      auto: true
      paths:
        - "**/*.tf"
        - ".terraform.lock.hcl"
```

### リファレンス

| キー | 必須 | デフォルト | 説明 |
|---|---|---|---|
| `version` | はい | | 設定ファイルの形式のバージョン。`1` を指定します。 |
| `projects` | はい | | プロジェクトのリスト。 |
| `projects[].name` | はい | | 重複しないプロジェクト名。`-p` での指定や、ラベルとアーティファクトの名前に使われます。 |
| `projects[].dir` | はい | | Terraform のルートモジュールのディレクトリ。リポジトリのルートからの相対パスで指定します。Terraform のコマンドは、すべてここで実行されます。 |
| `projects[].workspace` | | `default` | Terraform の workspace。`terraform init` の後に選択され、存在しなければ作成されます。 |
| `projects[].terraform.version` | | 入力 `default_terraform_version` の値（`latest`） | インストールする Terraform のバージョン。`1.9.8` のような正確なバージョンか、`latest` を指定します。`~> 1.9` のような範囲は指定できません。 |
| `projects[].terraform.exec_path` | | | インストールする代わりに使う Terraform バイナリのパス。`terraform.version` も設定していて、バイナリのバージョンが異なる場合、mu は失敗します。 |
| `projects[].terraform.vars` | | | `plan` と `import` に `-var` として渡す変数。`key=value` の形式で指定します。 |
| `projects[].terraform.var_files` | | | `plan` と `import` に `-var-file` として渡すファイル。`dir` からの相対パスで指定します。 |
| `projects[].terraform.backend_config_path` | | | `init` に `-backend-config` として渡すファイル。`dir` からの相対パスで指定します。 |
| `projects[].terraform.backend_config` | | | `init` に `-backend-config=key=value` として渡すマップ。 |
| `projects[].plan.paths` | はい | | プロジェクトに属するファイルのパターン。`dir` からの相対パスで、1 つ以上指定します。[パスのパターン](#パスのパターン)を参照してください。 |
| `projects[].plan.auto` | | `false` | プルリクエストで一致するファイルが変更されたときに、自動で plan します。 |
| `projects[].apply.require_approvals` | | `0` | このプロジェクトで `mu apply` を実行するために必要な承認レビューの数。リポジトリへの書き込み権限を持つレビュアーごとに最新のレビューだけを見て、それがプルリクエストの最新コミットを承認している場合にだけ数えます。デフォルトブランチから読み込みます（[apply の条件](#apply-の条件)を参照）。 |
| `projects[].apply.require_mergeable` | | `true` | GitHub がプルリクエストのマージを許可しているときにだけ、このプロジェクトで `mu apply` を実行するかどうか。コンフリクトがあるプルリクエストは、設定にかかわらず適用されません。デフォルトブランチから読み込みます（[apply の条件](#apply-の条件)を参照）。 |
| `projects[].apply.require_undiverged` | | `true` | plan の後にベースブランチがこのプロジェクトを変更した場合に、`mu apply` がその plan の適用を拒否するかどうか。デフォルトブランチから読み込みます（[apply の条件](#apply-の条件)を参照）。 |
| `projects[].lock_label_color` | | ランダム | プロジェクトのロックラベルの色。`d93f0b` のように、`#` を付けない 16 進カラーコードで指定します。 |

`backend_config` または `backend_config_path` を設定すると、`terraform init` は `-reconfigure` 付きで実行されます。

mu は Terraform を実行する前にこのファイルを検査し、次の場合は `invalid config` で失敗します。必須のキーがない場合、この表にないキーがある場合（`require_approval` のような打ち間違いなど）、2 つのプロジェクトの名前が同じ場合、`plan.paths` のパターンが正しくない場合、Terraform のバージョンが正確に指定されていない場合です。

### パスのパターン

`plan.paths` のパターンの構文は `.dockerignore` と同じで、プロジェクトの `dir` を基準にします。

| パターン | 一致するファイル |
|---|---|
| `*.tf` | `dir` 直下の `.tf` ファイル（サブディレクトリは含まない） |
| `**/*.tf` | `dir` とすべてのサブディレクトリにある `.tf` ファイル |
| `*.tf*` | `dir` 直下の `.tf` や `.tfvars` などのファイル（`.terraform.lock.hcl` は含まない） |
| `.terraform.lock.hcl` | プロジェクトの依存関係ロックファイル |
| `**` | `dir` 以下のすべてのファイル |
| `!**/*.md` | それより前のパターンに一致した Markdown ファイルを除外 |

パターンは、プルリクエストで変更されたファイルと照合されます。後に書いたパターンが優先されるので、除外（`!`）は、対象を絞り込みたいパターンより後に書いてください。

`**` を使わない場合は、`.terraform.lock.hcl` も指定してください。指定しないと、プロバイダーの更新だけを行うプルリクエストは plan されません。

### apply の条件

`mu apply` は、`require_approvals` など `apply` の下の設定を、リポジトリのデフォルトブランチにある設定ファイルから読み込みます。そうしないと、プルリクエストが、自分に必要な承認数を自分で減らせてしまうためです。これらの設定の変更は、デフォルトブランチにマージされてから有効になります。ほかのブランチへのプルリクエストでも同じです。それ以外の設定は、プルリクエストの設定ファイルから読み込みます。

- 設定ファイルは、デフォルトブランチの `config_path` のパスに存在している必要があります。そこにマージされるまで、`mu apply` は何も適用しません。
- デフォルトブランチのプロジェクトは、`name`、`dir`、`workspace` の組で探します。プルリクエストがプロジェクトを追加した場合や、これらのどれかを変更した場合は、デフォルトブランチで最も厳しいプロジェクトと同じ数の承認が必要です。そのプロジェクト自身の `require_approvals` のほうが大きければ、その数が必要です。`require_mergeable` も同じで、デフォルトブランチのどれかのプロジェクトか、そのプロジェクト自身の設定が求めていれば、プルリクエストがマージ可能でなければなりません。`require_undiverged` も同じです。

`require_mergeable` が有効な場合、`mu apply` は、GitHub が報告するマージ状態が `clean`、`unstable`、`has_hooks` のいずれかのときにだけ実行されます。`blocked` の場合、mu はその理由を調べます。必須の `mu/apply` ステータスが成功していないことだけが理由なら、それを変えられるのは `mu apply` だけなので、実行を続けます（[apply 後のマージの強制](#apply-後のマージの強制)を参照）。ほかにレビューやチェックの不足などの理由があれば、それをコメントし、何も適用しません。

`require_undiverged` が有効な場合、`mu apply` は、ほかのプルリクエストのマージなどでベースブランチがプロジェクトを変更する前に作成された plan を適用しません。適用される内容が、マージされる内容と異なってしまうためです。mu は変更されたファイルをコメントし、`mu plan` をもう一度実行するよう求めます。

- 数えるのは `plan.paths` に一致するファイルだけなので、ベースブランチへのマージのほとんどは影響しません。共有モジュールなど、`dir` の外のファイルをプロジェクトが使う場合は、`../modules/**` のように `plan.paths` に追加してください。設定ファイル自体の変更は数えません。
- mu は、ベースブランチのコミットを plan と一緒に保存します。ワークフローが `refs/pull/<number>/merge` ではなくプルリクエストの先頭コミットをチェックアウトしている場合、ベースブランチのその後の変更は plan に含まれません。その場合は、ベースブランチをプルリクエストにマージするか、リベースしてください。
- plan のときに `git` が必要です。`git` がない場合、mu はログに警告を出し、`mu apply` は確認せずに plan を適用します。

### 環境変数

設定ファイル内の `${NAME}` と `$NAME` は、ファイルを解析する前に、mu のステップの環境変数で置き換えられます。定義されていない変数は空文字列になります。

```yaml
- name: mu
  uses: yu-icchi/mu@v0
  env:
    TERRAFORM_VERSION: 1.9.8
```

```yaml
terraform:
  version: ${TERRAFORM_VERSION}
```

この置き換えはファイル全体に適用されるため、値に `$` という文字そのものを使うのは避けてください。

## コマンド

プルリクエストに次の形式でコメントします。

```
mu <command> [flags] [-- terraform flags]
```

- コメントは `mu <command>` で始まる 1 行でなければなりません。
- `mu help` 以外のコマンドを実行できるのは、リポジトリへの書き込み権限を持つ人だけです。それ以外の人がコメントすると、mu はコマンドを実行しなかったことを返信し、ジョブは失敗します。GitHub App のボットは、書き込み権限がないものとして扱われます。ほかのツールからコマンドを実行するには、書き込み権限を持つユーザーのトークンでコメントしてください。
- mu のフラグを先に書きます。`--` より後のフラグは Terraform に渡されます。引数はシェルのコマンドと同じように分割されるので、空白を含む値は引用符で囲んでください。
- `plan`、`apply`、`unlock` はデフォルトで有効です。`import` と `state` は、入力 [`allow_commands`](#入力) で有効にします。`help` はいつでも使えます。
- mu はコマンドを受け付けると、コメントにリアクション（デフォルトは 👍）を付けます。

| コマンド | 説明 |
|---|---|
| `mu plan [-p PROJECT] [-w WORKSPACE] [-- TERRAFORM_FLAGS]` | 変更されたプロジェクト、または `PROJECT` だけを plan します。 |
| `mu apply [-p PROJECT] [-w WORKSPACE]` | 変更されたプロジェクト、または `PROJECT` だけの保存済み plan を適用します。 |
| `mu unlock [-p PROJECT] [-w WORKSPACE] [--force-unlock LOCK_ID]` | mu のロックを解放し、保存済みの plan を削除します。Terraform の state のロックを強制的に解除することもできます。 |
| `mu import [-p PROJECT] [-w WORKSPACE] ADDRESS ID [-- TERRAFORM_FLAGS]` | 1 つのプロジェクトで `terraform import` を実行します。 |
| `mu state [-p PROJECT] [-w WORKSPACE] rm ADDRESS... [-- -dry-run]` | 1 つのプロジェクトで `terraform state rm` を実行します。 |
| `mu help` | 使い方を表示します。 |

コマンドの実行に必要なプルリクエストの状態:

| コマンド | 条件 |
|---|---|
| `mu plan` | ベースブランチとのコンフリクトがないこと。レビュアーが plan を確認できるように、下書きのときやレビューの前でも実行できます。 |
| `mu apply` | コンフリクトがなく、各プロジェクトの [apply の条件](#apply-の条件)を満たすこと。デフォルトでは、GitHub がマージを許可している必要があります。 |
| `mu import`、`mu state rm` | GitHub がマージを許可していること。ここでも、必須の `mu/apply` ステータスは考慮されません。 |
| `mu unlock`、`mu help` | なし。 |

対象プロジェクトの選び方:

- `-p` を付けない場合、`plan.paths` がプルリクエストの変更ファイルに一致するすべてのプロジェクトが対象になります。`plan.auto` の設定は関係ありません。
- `-p PROJECT`（または `-project`）は、その名前のプロジェクトを対象にします。
- `-w WORKSPACE`（または `-workspace`）は、対象をその workspace のプロジェクトに絞り込みます。たとえば `mu apply -w staging` は、変更されたプロジェクトのうち `workspace` が `staging` のものだけを適用します。`-w default` は、`workspace` を指定していないプロジェクトにも一致します。

`plan` と `apply` は、対象のプロジェクトであっても、プルリクエストで変更されていなければスキップします。変更ファイルが `plan.paths` に一致するか、`dir` の下にあれば、変更されたとみなします。`-p` で指定したプロジェクトも同じです。

### `mu plan`

```
mu plan
mu plan -p production
mu plan -p production -- -var image_tag=v1.2.3 -var-file=extra.tfvars
mu plan -p production -- -destroy
mu plan -w staging
```

`terraform init` と `terraform plan` を実行し、plan ファイルを、プロジェクトとコミットの名前が付いたアーティファクトとして保存します。同じプロジェクトとコミットの以前の plan は置き換えられます。

複数のプロジェクトを plan していて 1 つが失敗しても、mu は残りを plan して保存し、その後でジョブを失敗させます。自動 plan でも同じです。

`--` の後に指定できる Terraform のフラグ:

| フラグ | 説明 |
|---|---|
| `-var KEY=VALUE` | プロジェクトの `terraform.vars` の後に追加されます。複数回指定できます。 |
| `-var-file FILE` | プロジェクトの `terraform.var_files` の後に追加されます。`dir` からの相対パスで指定します。複数回指定できます。 |
| `-destroy` | リソースを破棄する plan を作成します。 |

`plan.auto: true` のプロジェクトは、push のたびに plan し直されます。それ以外のプロジェクトでは、新しいコミットを push した後に `mu plan` をもう一度実行してください。`mu apply` は、以前のコミットの plan を適用しません。

コメントの後に新しいコミットが push されると、ワークフローがそれより前のコードをチェックアウトしていることがあります。その場合、mu は何も plan せず、`mu plan` をもう一度実行するよう求めます。古いコードの plan が最新コミットの plan として保存されるのを防ぐためです。この確認には `git` を使います。コンテナジョブなどで `git` がインストールされていない場合、mu は警告をログに出し、確認せずに plan します。

### `mu apply`

```
mu apply
mu apply -p production
mu apply -w staging
```

対象の各プロジェクトについて、プルリクエストがマージ可能か、必要な承認があるかを確認し（[apply の条件](#apply-の条件)を参照）、保存済みの plan ファイルをダウンロードして `terraform apply` を実行します。適用するのは、プルリクエストの最新コミットの plan だけです。plan の後に新しいコミットが push された場合や、すでに適用済みの場合など、該当する plan がないときは、`mu plan` を実行するよう求めます。デフォルトでは、plan の後にベースブランチがプロジェクトを変更した場合も適用しません。一部のプロジェクトにだけ plan がある場合は、それらを適用し、スキップしたプロジェクトをコメントします。

プロジェクトは 1 つずつ適用され、最初の失敗で止まります。適用したプロジェクトの plan ファイルは削除されます。残りのプロジェクトの plan ファイルは保持されるので、問題を解決した後に `mu apply` で続きから適用できます。失敗した apply がすでに何かを変更していて、保存済みの plan が古い（stale）と Terraform が報告した場合は、`mu plan` をもう一度実行してください。

ロックは apply の後も維持され、プルリクエストのクローズ時に解放されます。適用した後はプルリクエストをマージしてください。マージしない場合は `mu unlock` を実行してください。

### `mu unlock`

```
mu unlock
mu unlock -p production
mu unlock -p production --force-unlock 6f3c1e2a-0000-0000-0000-000000000000
```

このプルリクエストが持つ対象プロジェクトのロックを解放し、保存済みの plan を削除し、プルリクエストの[実行中ラベル](#実行中のロック)を外します。実行中ラベルは、対象のプロジェクトがなくても外します。

`-p` を付けない場合の対象は、`plan.paths` が変更ファイルに一致するプロジェクトと、このプルリクエストがロックしているすべてのプロジェクトです。そのため、ロックが残ることはありません。プルリクエストがクローズされたときも、mu は同じ処理を実行します。

`mu unlock` は、コンフリクトがあるときも含め、プルリクエストの状態に関係なく実行できます。

`--force-unlock LOCK_ID` を付けると、`terraform force-unlock LOCK_ID` も実行し、Terraform の **state** のロックを解除します。実行がキャンセルされてロックが残ったときなどに使います。対象にできるのは 1 つのプロジェクトだけなので、複数が一致する場合は `-p` を付けてください。

### `mu import`

```
mu import -p production aws_s3_bucket.logs my-log-bucket
mu import -p production 'aws_iam_user.users["alice"]' alice -- -var-file=extra.tfvars
```

1 つのプロジェクトで `terraform import ADDRESS ID` を実行します。次の条件が必要です。

- `allow_commands` に `import` が含まれている。
- 対象のプロジェクトが 1 つだけである。複数が一致する場合は `-p` を使います。
- プロジェクトに最新コミットの保存済み plan がある。先に `mu plan` を実行してください。

`--` の後の `-var` と `-var-file` は、`mu plan` と同じように使えます。state が変わるため、保存済みの plan は実行後に削除されます。`mu apply` の前に、`mu plan` をもう一度実行してください。

### `mu state rm`

```
mu state -p production rm aws_s3_bucket.logs
mu state -p production rm aws_s3_bucket.logs aws_s3_bucket.assets -- -dry-run
```

1 つのプロジェクトで、アドレスごとに `terraform state rm` を実行します。`allow_commands` に `state` が含まれていて、対象のプロジェクトが 1 つだけである必要があります。`-- -dry-run` を付けると、削除される内容の表示だけを行います。あるアドレスで失敗しても、mu は残りのアドレスを試し、それぞれの結果をコメントしてから、ジョブを失敗させます。

## ロック

### プロジェクトのロック

プルリクエストがプロジェクトを plan または apply すると、mu はラベル `mu_lock_<project>`（説明は `PR: #<number>`）を作成し、プルリクエストに付けます。このラベルがある間、**ほかの**プルリクエストからそのプロジェクトに対して `plan`、`apply`、`import`、`state rm` を実行すると、次のように失敗します。

> 🔒 **Plan Failed** This project is currently locked by PR: #12

これにより、2 つのプルリクエストが同じインフラを同時に変更するのを防ぎます。ロックは次のときに解放されます。

- プルリクエストがクローズまたはマージされたとき
- プルリクエストで `mu unlock` が実行されたとき
- `mu_lock_<project>` ラベルが手動で削除されたとき

### 実行中のロック

1 つのプルリクエストで同時に実行できる mu のコマンドは 1 つだけです。コマンドの実行中は、プルリクエストに `mu_in_progress_<number>` ラベルが付きます。その間、同じプルリクエストのほかのコマンドは拒否され、その旨がコメントされます。ラベルは、コマンドが終わると外れます。実行がキャンセルされた場合も同じです。ただし GitHub は、キャンセルから約 10 秒で実行を強制終了します。Terraform の停止にそれより長くかかるとラベルが残るので、ラベルを削除するか、`mu unlock` とコメントしてください。同じ理由で state のロックが残ることもあります（[トラブルシューティング](#トラブルシューティング)を参照）。

## 結果の表示

### プルリクエストのコメント

plan と apply のたびに、プロジェクト、ディレクトリ、workspace、Terraform の要約行、警告をコメントします。plan のコメントには、変更内容の色付きの差分と、次に実行するコマンドも表示します。失敗した場合は、エラー出力とともに投稿します。

新しい結果を投稿するとき、mu はそのプルリクエストにある以前の plan、apply、init のコメントを最小化します。そのため、開いた状態で表示されるのは最新の結果だけです。1 つのコメントに収まらない出力は、複数のコメントに分割します。

### コミットステータス

mu は、プロジェクトとコマンドごとに、プルリクエストの先頭コミットへコミットステータスを設定します。ステータスは、ワークフローの実行ページにリンクします。

- `mu/plan: <project>`: plan の要約。例: `Plan: 1 to add, 0 to change, 0 to destroy.`
- `mu/apply: <project>`: `Apply succeeded.` plan してから適用するまでは保留（pending）です。plan に変更がなければ適用するものがないので、`No changes to apply.` で成功になります。
- `mu/apply`: 全体のステータス。例: `1 of 2 projects applied.` `-p` を付けない `mu apply` の対象になるすべてのプロジェクトが、適用済みか変更なしになると成功します。プルリクエストがどのプロジェクトも変更していない場合も成功します。`plan.auto` を設定していないプロジェクトも含まれるので、先に `mu plan` を実行する必要があります。

`mu/apply` のステータスは、[`allow_commands`](#入力) に `apply` が含まれている場合にだけ設定されます。ステータスはコミットごとのものなので、新しいコミットが push されると最初からになります。`mu import` と `mu state rm` を実行した場合も、もう一度 plan が必要になるため、保留に戻ります。

### apply 後のマージの強制

変更が適用される前にプルリクエストがマージされるのを防ぐには、ブランチ保護ルールかルールセットで、`mu/apply` ステータスをブランチの必須ステータスにします。ステータスのソースには GitHub Actions を選んでください。GitHub の候補にステータスがまだ表示されない場合は、先にプルリクエストを作成し、mu に一度設定させてください。

- 必須にするのは `mu/apply` だけにし、プロジェクトごとのステータスは必須にしないでください。プロジェクトを変更しないプルリクエストには、そのプロジェクトのステータスが設定されないため、マージできなくなります。
- `mu apply` は、プルリクエストがマージ可能かを確認するときに自分のステータスを無視するので、必須にした後も実行できます。そのためには、上の[ワークフロー](#ワークフロー)のように、ジョブに `checks: read` の権限が必要です。
- mu がこのステータスを設定するようになる前に作成されたプルリクエストには、次の push か `mu plan` で設定されます。フォークからのプルリクエストは、自動 plan のトークンが読み取り専用なので、`mu plan` とコメントしてください。
- プロジェクトは、プルリクエストの設定ファイルから読み込みます。設定ファイルからプロジェクトを削除するプルリクエストは、そのプロジェクトを適用しなくてもマージできるので、設定ファイルの変更はレビューしてください。
- これはミスを防ぐもので、悪用を防ぐものではありません。書き込み権限を持つ人は、コミットステータスを自分で設定できます。

### ジョブサマリー

各コマンドの Terraform の出力全体を、ワークフロー実行のジョブサマリーに書き込みます。無効にするには `disable_summary_log: true` を設定します。[`MU_MASKS`](#機密情報のマスク) の値は、ここでもマスクされます。

## アクションの入力と出力

### 入力

| 入力 | デフォルト | 説明 |
|---|---|---|
| `github_token` | `${{ github.token }}` | コメント、ラベル、ステータス、アーティファクトに使うトークン。 |
| `config_path` | `.github/mu.yml` | 設定ファイルのパス。 |
| `allow_commands` | `plan,apply,unlock` | 実行を許可するコメントコマンド。`plan`、`apply`、`unlock`、`import`、`state` をカンマ区切りで指定します。`help` は常に許可されます。 |
| `default_terraform_version` | `latest` | `terraform.version` を設定していないプロジェクトの Terraform のバージョン。正確なバージョンか、`latest` を指定します。 |
| `disable_summary_log` | `false` | Terraform の出力をジョブサマリーに書き込みません。 |
| `emoji_reaction` | `+1` | mu が受け付けたコメントに付けるリアクション。`+1`、`-1`、`laugh`、`confused`、`heart`、`hooray`、`rocket`、`eyes` のいずれか。 |
| `provider_plugin_cache` | `false` | Terraform のプロバイダープラグインを、`actions/cache` で実行間にわたってキャッシュします。 |
| `plan_retention_days` | `7` | plan ファイルを Actions のアーティファクトに保存する日数。`mu apply` の前に期限が切れた場合は、plan をやり直す必要があります。空または `0` にすると、リポジトリのアーティファクト保持期間に従います。 |

mu が自分の以前のコメントを最小化するのは、`github-actions` として投稿する場合、つまりデフォルトの `github_token` を使う場合だけです。

### 出力

| 出力 | 説明 |
|---|---|
| `projects` | この実行で plan または apply したプロジェクトの JSON 配列。 |

```json
[
  {
    "name": "production",
    "dir": "terraform/production",
    "workspace": "default",
    "mode": "plan",
    "result": "Plan: 1 to add, 0 to change, 0 to destroy.",
    "action_url": "https://github.com/OWNER/REPO/actions/runs/123456789"
  }
]
```

`mode` は `plan` または `apply` です。後のステップでは、`fromJSON(steps.mu.outputs.projects)` で読み取れます。

## plan ファイルの暗号化

plan ファイルには機密情報が含まれることがあります。また、Actions のアーティファクトは、リポジトリの読み取り権限を持つ人なら誰でもダウンロードできます。環境変数 `MU_PLAN_ENCRYPTION_KEY` を設定すると、mu は plan ファイルをその鍵で暗号化してからアップロードします。

1. ランダムな鍵を生成し、Actions のシークレットとして保存します。例: `MU_PLAN_ENCRYPTION_KEY`

   ```sh
   openssl rand -base64 32
   ```

2. シークレットを、環境変数として mu のステップに渡します。ジョブの `env:` でもかまいません。

   ```yaml
   - name: "mu"
     id: mu
     uses: yu-icchi/mu@v0
     with:
       config_path: .github/mu.yaml
     env:
       MU_PLAN_ENCRYPTION_KEY: ${{ secrets.MU_PLAN_ENCRYPTION_KEY }}
   ```

mu が鍵を読み込むと、実行ログに `plan file encryption: enabled` と表示されます。

仕組み:

- `terraform plan` の後、mu は plan ファイルを暗号化して `<project>_<workspace>_<number>.tfplan.age` に書き出し、平文の plan ファイルを削除して、暗号化したファイルだけをアップロードします。アーティファクトの名前は、暗号化しない場合と同じです。アーティファクトには `<project>_<workspace>_<number>.tfplan.json` も含まれます。このファイルは暗号化されませんが、内容は plan に使われたベースブランチのコミットだけです。
- `mu apply` は、ダウンロードしたファイルを復号して適用した後、暗号化されたファイルと復号したファイルの両方を削除します。
- 暗号化は改ざんも検出します。別の鍵で暗号化された plan ファイルや、`mu plan` の後に変更された plan ファイルは適用されません。鍵を設定している間は、暗号化されていない plan ファイルも `mu apply` が拒否します。そのため、適用されるのは、必ず mu がこの鍵で暗号化した plan です。
- mu は起動時に、自分の環境変数から `MU_PLAN_ENCRYPTION_KEY` を取り除きます。そのため、Terraform、プロバイダー、プルリクエストのコードには引き継がれません。同じ理由で、[設定ファイル](#環境変数)からも参照できません。
- ファイルは [age](https://age-encryption.org) 形式で、鍵をパスフレーズとして使います（scrypt と ChaCha20-Poly1305）。scrypt による鍵の導出には、plan ファイルを暗号化または復号するたびに 1 秒ほどかかります。

暗号化された plan を自分で読むには、アーティファクトをダウンロードして展開し、`age --decrypt -o plan.tfplan <file>.tfplan.age` を実行して、パスフレーズに鍵を入力します。初期化済みのプロジェクトのディレクトリで `terraform show plan.tfplan` を実行すると、plan が表示されます。

鍵を設定、変更、削除すると、それ以前に作成した plan ファイルは適用できなくなります。その場合、`mu apply` は理由を説明し、`mu plan` をもう一度実行するよう求めます。ある実行で作成した plan は別の実行で適用されるため、リポジトリで mu を実行するすべてのワークフローで同じ鍵を使ってください。

## 機密情報のマスク

Terraform は、機密（sensitive）と指定された値を `(sensitive value)` と表示します。対象は、`sensitive = true` の変数と出力、`sensitive()` で囲んだ値、プロバイダーが機密と指定した属性です。まず、機密情報を Terraform で sensitive に指定してください。生成されたパスワードやシークレットストアから読み取った値のように、Terraform の中にしか存在しない値を隠す方法は、これだけです。

さらに安全策として `MU_MASKS` を設定すると、mu を通して出力される Terraform のすべての出力で、既知の値を `***` に置き換えます。対象は、プルリクエストのコメント、ジョブサマリー、ジョブログ、出力 `projects`、エラーメッセージです。GitHub はジョブログのシークレットをマスクしますが、mu が投稿するコメントはマスクしません。

```yaml
- name: "mu"
  id: mu
  uses: yu-icchi/mu@v0
  with:
    config_path: .github/mu.yaml
  env:
    TF_VAR_db_password: ${{ secrets.DB_PASSWORD }}
    MU_MASKS: env:TF_VAR_db_password,regexp:AKIA[0-9A-Z]{16}
```

| マスク | 置き換える対象 |
|---|---|
| `env:NAME` | mu のステップの環境変数 `NAME` の値。変数が空または未設定の場合は、何もマスクしません。 |
| `regexp:EXPR` | 正規表現 `EXPR` に一致する部分。[RE2 の構文](https://github.com/google/re2/wiki/Syntax)で書きます。空文字列に一致する正規表現は拒否されます。 |

- マスクは `,` で区切ります。`,` を含む正規表現を使う場合は、`MU_MASKS_SEPARATOR` に `;` などの別の区切り文字を設定してください。
- 各マスクの前後の空白は無視されるので、リストを複数行に分けて書けます。
- 形式は [tfcmt](https://github.com/suzuki-shunsuke/tfcmt) の `TFCMT_MASKS` と同じです。
- 実行ログには、マスクする値と正規表現の数（`masks: 1 values, 1 regular expressions`）と、空または未設定の `env:` の変数名が表示されます。

マスクの限界:

- マスクされるのは、指定したとおりの文字列だけです。Terraform が値を別の形（base64 や、JSON 内でエスケープされた形など）で出力した場合は、マスクされません。そのような値は sensitive に指定するか、その形に対するマスクを追加してください。
- ジョブログは 1 行ずつマスクされるため、複数行にわたる値はマスクされないことがあります。
- plan ファイルには、すべての値が残ります。アーティファクトを保護するには、[plan ファイルを暗号化](#plan-ファイルの暗号化)してください。

## セキュリティ

- **コマンドを実行できる人**: `issue_comment` のワークフローは、リポジトリのシークレットと書き込み可能なトークンを使って実行され、mu はプルリクエストのコードに対して Terraform を実行します。Terraform は `plan` の間にも任意のコードを実行できます（プロバイダーや external データソース）。つまり、mu を起動できる人は誰でも、あなたの認証情報を使えます。そのため mu は、書き込み権限を持つ人のコメントコマンドだけを実行します。特に公開リポジトリでは、上の[ワークフロー](#ワークフロー)にある `author_association` の条件も残してください。認証情報を設定するステップなど、mu より前のステップは、mu が権限を確認する前に実行されるためです。メンバーやコラボレーターでも読み取り権限しか持たないことがあるので、この条件だけでは不十分です。フォークからのプルリクエストは、内容を確認してから `mu plan` とコメントしてください。
- **Terraform の出力に含まれる機密情報**: plan と apply の出力は、プルリクエストのコメント、ジョブサマリー、ジョブログに書き込まれ、リポジトリの読み取り権限を持つ人は誰でも見られます。機密情報は Terraform で sensitive に指定し、安全策として既知の値を[マスク](#機密情報のマスク)してください。
- **plan ファイルに含まれる機密情報**: plan ファイルには、機密情報が平文で含まれることがあります。また、Actions のアーティファクトは、リポジトリの読み取り権限を持つ人なら誰でもダウンロードできます。`MU_PLAN_ENCRYPTION_KEY` を設定して[暗号化](#plan-ファイルの暗号化)してください。mu は、plan ファイルを適用したとき、`mu unlock` を実行したとき、プルリクエストがクローズされたときに、plan ファイルを削除します。それまでは以前のコミットの plan ファイルも残りますが、`mu apply` は使いません。それ以外の plan ファイルは、`plan_retention_days`（デフォルトは 7）の日数が過ぎると期限切れになります。
- **適用されるのは自分のリポジトリの plan ファイルだけ**: フォークからのプルリクエストのワークフローは、フォーク側のワークフローファイルで実行されます。そのため、ほかのプルリクエストの plan ファイルと同じ名前も含め、任意の名前のアーティファクトをあなたのリポジトリにアップロードできます。`mu apply` は、head リポジトリがあなたのリポジトリではない実行がアップロードしたアーティファクトを無視します。プライベートリポジトリで、フォークからのワークフローに書き込み可能なトークンを渡している場合は、フォークからのプルリクエストに対して、`mu apply` の前に `mu plan` のコメントで plan してください。書き込み権限を持つ人は、自分のブランチからアーティファクトをアップロードできます。[plan ファイルを暗号化](#plan-ファイルの暗号化)すると、あなたの鍵で作成されていない plan ファイルも拒否されます。
- **承認**: 公開リポジトリでは、誰でもプルリクエストを承認できます。そのため `apply.require_approvals` は、書き込み権限を持つレビュアーだけを数えます。また、適用されるすべての変更が確認済みになるように、新しいコミットが push されると、それまでの承認は数えられなくなります。必要な承認数は、どのブランチへのプルリクエストでも減らせないように、[デフォルトブランチ](#apply-の条件)から読み込みます。デフォルトブランチに push できる人は条件を変更できるので、デフォルトブランチを保護してください。
- **GitHub トークンは mu の中だけで使用**: mu は起動時に、自分の環境変数から `github_token` と `MU_PLAN_ENCRYPTION_KEY` を取り除きます。そのため、Terraform とプルリクエストのコードには引き継がれません。クラウドの認証情報など、ステップに渡したほかのシークレットは、Terraform やプルリクエストのコードからも見えます。
- **チェックサムによる mu バイナリの固定**: アクションは、このリポジトリのリリースから mu をダウンロードし、SHA-256 を `action.yaml` の値と照合します。そのため、リリース後に差し替えられたファイルは実行されません。
- **アクションのバージョンの固定**: アップグレードの時期を管理したい場合は、`v0.0.14` のようなタグか、コミット SHA を使ってください。

## 制限事項

- Linux x86_64 のランナーでのみ動作します。アクションは mu の `x86_64` 版をダウンロードし、`bash`、`curl`、`tar` を必要とします。mu が使う GitHub のアクションは Node.js 24 で動くため、セルフホストランナーではバージョン 2.327.1 以降が必要です。
- 扱えるイベントは `pull_request` と `issue_comment` だけです。`pull_request_target` には対応していません。
- `mu/apply` ステータスを必須にすると、マージキューは使えません。mu は、キューのコミットに対しては実行されないためです。
- GitHub はマージを妨げている理由を返さないため、mu は、レビュー、会話、必須のチェックという一般的な理由を調べます。必須の `mu/apply` ステータスがマージを妨げている場合、`mu apply` は、署名のないコミットや必須のデプロイなど、ほかの理由があっても気付きません。その場合も、マージ時には GitHub が確認します。

## トラブルシューティング

| 症状 | 原因と対処 |
|---|---|
| コメントしても何も起こらない | コメントは `mu <command>` で始まる 1 行でなければなりません。`allow_commands` にないコマンドには、"unknown command" と返信されます。上の[ワークフロー](#ワークフロー)では、オーナー、メンバー、コラボレーター以外のコメントは無視されます。 |
| `mu ... was not run, because ... does not have write access to this repository` | コマンドを実行できるのは、[書き込み権限](#コマンド)を持つ人だけです。権限を持つ人にコメントを依頼するか、write、maintain、admin のいずれかのロールを付与してもらってください。GitHub App のボットはコマンドを実行できません。 |
| `mu ... was not run, because the pull request cannot be merged` | このコマンドを実行するには、GitHub がプルリクエストのマージを許可している必要があります（[コマンド](#コマンド)を参照）。コメントに理由が表示されるので、コンフリクトを解消する、ブランチを更新する、下書きをレビュー可能にする、必須のレビューやチェックを満たす、のいずれかで対処してください。GitHub がまだ確認中の場合は、少し待ってから再試行してください。この条件なしで `mu apply` を実行するプロジェクトには、[`require_mergeable: false`](#apply-の条件) を設定します。 |
| `GitHub blocks it for a reason that mu cannot see` | mu から見えるレビュー、会話、必須のチェックには問題がないのに、GitHub がマージを妨げています。署名のないコミットや必須のデプロイなどがないか、プルリクエストのマージ欄を確認してください。ブランチに push できる人を制限するルールに mu のトークンが含まれていないことが、理由の場合もあります。その理由に問題がなければ、[`require_mergeable: false`](#apply-の条件) を設定してください。 |
| ジョブが `find out why merging the pull request is blocked: ...` で失敗する | mu が、プルリクエストのレビュー、チェック、ルールのいずれかを読み取れませんでした。上の[ワークフロー](#ワークフロー)のように、ジョブに `checks: read` の権限を付けてください。 |
| `mu/apply` ステータスが保留のままになる | 適用されていないプロジェクトがあります。どのプロジェクトかは `mu/apply: <project>` のステータスでわかりますが、まだ plan していないプロジェクトは表示されません。`mu plan` と `mu apply` を実行してください。適用する予定がなければ、プルリクエストをクローズしてください。 |
| `This project is currently locked by PR: #N` | ほかのプルリクエストが[プロジェクトのロック](#プロジェクトのロック)を持っています。そのプルリクエストを完了またはクローズするか、そこで `mu unlock` を実行するか、`mu_lock_<project>` ラベルを削除してください。 |
| `The operation was canceled because #N is currently in progress` | このプルリクエストで、mu の別のコマンドが実行中です。実行中のものがなければ、`mu_in_progress_<number>` ラベルを削除するか、`mu unlock` とコメントしてください。 |
| `Nothing was planned, because the code that is checked out (...) is not that of the latest commit` | `mu plan` のコメントの後に、新しいコミットが push されました。`mu plan` をもう一度実行してください。毎回起こる場合は、ワークフローがコメントに対して `refs/pull/<number>/merge` 以外をチェックアウトしているか、その上にコミットを追加しています（[ワークフロー](#ワークフロー)を参照）。 |
| `There is no saved plan of the latest commit` | plan の後に新しいコミットが push されたか、plan が失敗したか、すでに適用されたか、`mu unlock` や `mu import` で削除されたか、期限が切れています。mu v0.0.12 以前で保存した plan も見つかりません。`mu plan` を実行してください。 |
| `The saved plan of the ... project was not applied, because ...` | plan の後にベースブランチがプロジェクトを変更したため、plan が古くなっています（[apply の条件](#apply-の条件)を参照）。コメントの案内に従い、`mu plan` をもう一度実行するか、ベースブランチの変更をプルリクエストに取り込んでください。コメントに `does not tell which commit` とある場合は、以前のバージョンの mu で作成した plan なので、一度 `mu plan` を実行してください。それでも適用したい場合は、`require_undiverged: false` を設定します。 |
| `The plan file for the ... project is encrypted, but MU_PLAN_ENCRYPTION_KEY is not set` | plan は[暗号化](#plan-ファイルの暗号化)されていますが、適用する側の実行に鍵がありません。シークレットがこのワークフローに渡されていない場合や、鍵を削除した場合に起こります。鍵を渡すか、`mu plan` をもう一度実行してください。 |
| `The plan file for the ... project is not encrypted, but MU_PLAN_ENCRYPTION_KEY is set` | plan は鍵を設定する前に作成されました。`mu plan` をもう一度実行してください。 |
| `Could not decrypt the plan file for the ... project` | plan が別の鍵で暗号化されているか（鍵を変更する前に作成した場合など）、`mu plan` の後にアーティファクトが変更されています。`mu plan` をもう一度実行してください。 |
| `There is no project to run mu plan on.`、`There is no project to plan.`、`The specified project could not be found.` | 変更ファイルに一致するプロジェクトがないか、`-w` で指定した workspace に対象がないか、`-p` で指定したプロジェクトをプルリクエストが変更していません（`plan.paths` に一致する変更ファイルも、`dir` の下の変更ファイルもない）。 |
| `Please limit to one target project.` | `mu import` と `mu state rm` は、一度に 1 つのプロジェクトしか対象にできません。`-p PROJECT` を付けてください。 |
| `At least N approvals are required before running mu apply.` | プロジェクトに `apply.require_approvals` が設定されています。数えられるのは、書き込み権限を持つ人が最新コミットに対して行った承認だけなので、最後の push より前の承認はやり直す必要があります。必要な承認レビューを得てから、もう一度 `mu apply` とコメントしてください。数がプルリクエストの設定と異なる場合は、[apply の条件](#apply-の条件)を参照してください。 |
| `Nothing was applied, because ... does not exist on the default branch` | `mu apply` は[apply の条件](#apply-の条件)をデフォルトブランチの設定ファイルから読み込みますが、`config_path` のパスにファイルがありません。先に設定ファイルをデフォルトブランチにマージしてください。ワークフローの中で生成したファイルでは不十分です。 |
| `the config file is outside the repository` | `config_path` がリポジトリの外を指しているため、`mu apply` はデフォルトブランチからファイルを読み込めません。設定ファイルをリポジトリの中に移してください。 |
| `invalid config` | [設定ファイル](#リファレンス)に間違いがあります。必須のキーがない、未知のキーがある、プロジェクト名が重複している、`plan.paths` のパターンが正しくない、Terraform のバージョンが `1.9.8` のような正確な値でも `latest` でもない、のいずれかで、該当箇所はメッセージに表示されます。メッセージに `on the default branch` とある場合は、デフォルトブランチのファイルに間違いがあるので、そのブランチで修正してください。 |
| `terraform version mismatch` | `terraform.exec_path` のバイナリが、`terraform.version` のバージョンと異なります。 |
| plan または apply の出力に `Error acquiring the state lock` と表示される | 中断された実行によって、Terraform の state のロックが残っています。`mu unlock -p PROJECT --force-unlock LOCK_ID` で解除してください。 |

## 開発

必要なもの: Go（`go.mod` に記載のバージョン）、`pkg/terraform` のテスト用の Docker（testcontainers で LocalStack を起動します）、[golangci-lint](https://golangci-lint.run/) v2。

```sh
make test                                  # go test -race ./...
make lint                                  # golangci-lint run
make build-linux-x86_64 VERSION=v0.0.0-dev # ./bin/mu_Linux_x86_64.tar.gz
```

### リリース手順

1. `main` で **Actions → release mu application → Run workflow** を開き、`v0.0.14` のような新しいバージョンを指定して実行します。`mu/v0.0.14` タグと、Linux 用バイナリを含むリリースが作成されます。ビルドだけを行うには、`dry_run` を有効にします。
2. ワークフローが、プルリクエスト `chore: Update mu version to v0.0.14` を作成します。このプルリクエストは、`action.yaml` を新しいリリースとその SHA-256 チェックサムに更新するものです。ワークフローは、公開されたファイルがビルドと一致することを確認してから、プルリクエストを作成します。これをマージします。
3. マージコミットにアクションのバージョンのタグを付け、push します。

   ```sh
   git tag v0.0.14 <merge commit> && git push origin v0.0.14
   ```

   その後、**Update Major Version** ワークフローが `v0` タグを移動し、`yu-icchi/mu@v0` の利用者に新しいリリースが届きます。

## ライセンス

[MIT](../LICENSE)
