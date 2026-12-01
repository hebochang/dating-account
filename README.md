# dating-account

99 相亲的账号、个人资料、发现推荐。部署进程为 `account-rpc`。可执行入口在 `cmd/server/`，业务实现位于 `internal/`。

## 用户名注册与密码登录

| 接口 | 请求体 | 成功结果 |
| --- | --- | --- |
| `POST /v1/account/password/register` | `{"username":"demo_99","password":"examplePassword2026","deviceId":"my-phone"}` | 创建用户并直接签发登录令牌，返回 `isNewUser: true` |
| `POST /v1/account/password/login` | 与注册相同 | 验证密码并签发登录令牌，返回注册时的 `userId` |

用户名支持 3–32 个英文字母、数字和下划线，忽略大小写。密码按原始 UTF-8 字符串处理，长度为 8–72 字节，保留空格。服务端使用 bcrypt 加盐保存密码哈希。注册和登录均接收可选的 `deviceId`，并要求 `Content-Type: application/json` 及 `Idempotency-Key` 请求头。每次操作生成新的 UUID，网络重试时在两分钟内复用同一 UUID 和请求体。

注册成功后即可使用返回的 `accessToken` 调用 HTTP 或 WebSocket 接口，刷新使用 `POST /v1/account/refresh`。用户名已注册时返回 HTTP 409，格式错误返回 400，密码错误或用户名不存在返回 401。同一账号连续输错密码 5 次后，暂停密码登录 1 分钟。密码注册创建独立账号，微信身份仍通过原接口认证。

在并列的 dating-platform 仓库运行 `make dev-account`，即可启动 MySQL、执行数据库迁移并运行本机服务。密码联调可以单独进行，无需填写微信凭据。

## 微信移动应用登录与注册

React Native App 通过微信开放平台移动应用 SDK 发起授权，核对回调的 `state` 后拿到一次性 `code`。服务端向微信兑换身份，使用配置的 AppID 与微信返回的 OpenID 查找账号，首次授权时自动注册。客户端使用本平台签发的令牌调用后续接口。

| 接口 | 请求体 | 成功结果 |
| --- | --- | --- |
| `POST /v1/account/login` | `{"code":"微信授权码","deviceId":"可选的安装标识"}` | 首次登录有 `isNewUser: true`，再次登录返回同一个 `userId` |
| `POST /v1/account/refresh` | `{"refreshToken":"当前刷新令牌","deviceId":"登录时的安装标识"}` | 返回新的一对令牌，客户端一起替换 |

请求头为 `Content-Type: application/json` 和 `Idempotency-Key`。客户端每次新操作生成一个 UUID，网络重试时复用原键和原请求体。服务端在两分钟内支持同一授权或刷新操作重试。若登录时传了 `deviceId`，后续刷新使用同一值。

响应包含 `userId`、`accessToken`、`refreshToken` 和 `expiresAt`。按 ProtoJSON 约定，`isNewUser` 缺省表示 false。访问令牌最长 1 小时，会话最长 30 天。HTTP 请求携带 `Authorization: Bearer <accessToken>`，WebSocket 认证帧使用 `{"type":"authenticate","token":"<accessToken>"}`。授权码已过期或被其他请求使用时，客户端应重新发起微信授权。

在并列的 dating-platform 仓库中运行 `bash deploy/setup-local-env.sh`，在被 Git 忽略的 `deploy/.env` 填入服务端配置 `WECHAT_APP_ID` 和 `WECHAT_APP_SECRET`，然后运行 `make dev-wechat`。该命令启动 MySQL，应用账号表迁移，并在本机启动客户端联调所需的四个 Go 进程。本机 HTTP 接口位于 `http://127.0.0.1:18080`。数据库集成测试可在已应用账号迁移的测试库上执行，数据库连接串由 `ACCOUNT_TEST_MYSQL_DSN` 环境变量传入。

## 本地开发

在并列克隆的仓库中，从 `dating-platform` 执行 `make workspace`。回到本仓库执行：

```sh
make test GO=../dating-platform/scripts/go
make build GO=../dating-platform/scripts/go
```

使用独立检出的仓库时，安装 Go 1.27.4 后执行 `make test build`。Go 会按 `go.mod` 下载 `dating-shared` 的版本。私有托管时需配置该依赖的读取权限。每个进程使用独立的 YAML 配置，联调启动、镜像构建、端口及部署说明见并列的 `dating-platform/README.md`。

## 构建本模块镜像

从本仓库执行，`shared` 指向与当前版本匹配的公共库检出目录。

```sh
docker buildx build --load --build-context shared=../dating-shared -t dating-account:local .
```
