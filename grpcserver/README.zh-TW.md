# grpcserver：生命週期中的 gRPC server

[English](README.md)

`grpcserver` 把 gRPC server 包成 `obj.Server`：由生命週期啟動，關閉時優雅地停止。它內建標準的 health service 和一串預設 interceptor，並保留位置給應用程式的 service 與 interceptor。它的用途是服務之間的 API；兩端共用的慣例放在 [grpcx](../grpcx/README.zh-TW.md)。

## 設定方式

```go
wire.Build(
	metrics.ProvideSet,    // *metrics.Registry（nil 代表關閉指標）
	grpcserver.ProvideSet, // 先讀設定，再建立 server
	handler.ProvideSet,    // 提供 ServiceRegistries 與 Interceptors
	...
)
```

應用程式要提供兩個值：

```go
// ServiceRegistries：server 回應的所有 service。
func (h *Wallets) Register(s grpc.ServiceRegistrar) { walletv1.RegisterWalletServiceServer(s, h) }

func ProvideServiceRegistries(w *Wallets) grpcserver.ServiceRegistries {
	return grpcserver.ServiceRegistries{w}
}

// Interceptors：應用程式自己的 interceptor，在預設的之後執行。
// 沒有的話也要提供一個空值。
func ProvideInterceptors(cfg *Config) grpcserver.Interceptors {
	return grpcserver.Interceptors{
		Unary:  []grpc.UnaryServerInterceptor{grpcx.InternalTokenUnaryServerInterceptor(cfg.InternalToken)},
		Stream: []grpc.StreamServerInterceptor{grpcx.InternalTokenStreamServerInterceptor(cfg.InternalToken)},
	}
}
```

最後把 `*grpcserver.GrpcServer` 加進生命週期的物件清單。

## 設定檔

從 `servers.grpc-server` 讀取：

```yaml
servers:
  grpc-server:
    host: ${GRPC_SERVER_HOST:}
    port: ${GRPC_SERVER_PORT:9090}
    reflection: ${GRPC_REFLECTION:false}
    maxRecvMsgSize: 0            # bytes；0 維持 gRPC 預設的 4 MiB
    maxConnectionAge: 30m        # 0 代表 30m
    maxConnectionAgeGrace: 30s   # 0 代表 30s
```

| 欄位 | 預設 | 意義 |
|---|---|---|
| `host`、`port` | — | server 監聽的位址；host 空白代表所有介面。port 一定要設定：0 會隨機挑一個 |
| `reflection` | 關閉 | 提供 reflection service，給 `grpcurl` 等工具使用。它會描述所有 service，在意這點的環境請保持關閉 |
| `maxRecvMsgSize` | 4 MiB | server 接收的訊息大小上限 |
| `maxConnectionAge` | 30 分鐘 | 連線滿這個時間就關閉，讓 client 重新連線、分散到 Kubernetes Service 後面的各個 pod（Service 分配的是連線，不是呼叫） |
| `maxConnectionAgeGrace` | 30 秒 | 連線到期時，進行中的呼叫還有多少時間可以完成 |

client 可以每 10 秒 ping 一次，即使沒有進行中的呼叫也不會被斷線。

## Interceptor

在這些之前，每次呼叫會先有一個延續呼叫端 trace 的 server span（[tracing](../tracing/README.zh-TW.md)，啟用時）；health check 沒有。接著依序經過以下 interceptor，最外層在前：

| 順序 | Interceptor | 作用 |
|---|---|---|
| 1 | metrics | 依方法與狀態碼統計次數與耗時（[metrics](../metrics/README.zh-TW.md)）；Registry 是 nil 時不加 |
| 2 | logging | 呼叫結束時寫一行日誌，包含方法、狀態碼、耗時與已記錄 trace 的 `trace_id`；health check 不寫 |
| 3 | recovery | panic 會連同 stack 寫入日誌，並回覆 `Internal`（"internal error"）；server 繼續服務 |
| 4 | 錯誤轉狀態 | `grpcx.ErrorUnaryServerInterceptor`：有註冊 gRPC 對應的錯誤碼，會轉成對應的狀態，並帶上 errorx 錯誤碼與訊息；其他錯誤寫入日誌並回覆 `Internal`（"internal error"），呼叫方看不到細節 |
| 5 | protovalidate | 違反 [protovalidate](https://github.com/bufbuild/protovalidate) 規則的請求，在 handler 執行前就回覆 `InvalidArgument` |
| 6 | 應用程式的 | `Interceptors.Unary` 和 `Interceptors.Stream`，依清單順序 |

handler 回傳錯誤的方式跟 HTTP handler 一樣：

```go
func (h *Wallets) Debit(ctx context.Context, req *walletv1.DebitRequest) (*walletv1.DebitResponse, error) {
	if balance < req.GetAmount() {
		return nil, errorx.Errorf(CodeInsufficientBalance, "balance too low") // 若有註冊，回覆 FailedPrecondition
	}
	...
}
```

## Health 與關閉

- server 執行期間，標準的 health service（`grpc.health.v1.Health`）回覆 `SERVING`。內部 token 的 interceptor 會放行它，所以 Kubernetes 的 gRPC probe 不需要 token。
- `Close` 會先讓 health service 回覆 `NOT_SERVING`，再等進行中的呼叫完成（`GracefulStop`）。如果生命週期的關閉 context 先到期，剩下的呼叫會被中斷。
- `Server()` 回傳底層的 `*grpc.Server`，供測試在自己的 listener 上啟動（例如 `bufconn`）。

## API

| 名稱 | 用途 |
|---|---|
| `New(cfg, registries, interceptors, metrics, logger)` | 建立 server；`ProvideSet` 會呼叫它 |
| `ProvideSet` | wire set：`ProvideGrpcServerConfig` 與 `New` |
| `ServiceRegistry`、`ServiceRegistries` | 應用程式提供：它的 service |
| `Interceptors` | 應用程式提供：它自己的 interceptor |
| `GrpcServerConfig` | 上面的設定 |
| `(*GrpcServer).Server()` | `*grpc.Server`，供測試使用 |

## 在測試中

```go
srv, err := grpcserver.New(&grpcserver.GrpcServerConfig{}, grpcserver.ServiceRegistries{h},
	grpcserver.Interceptors{}, nil, nil, zaptest.NewLogger(t))
lis := bufconn.Listen(1 << 20)
go func() { _ = srv.Server().Serve(lis) }()
t.Cleanup(srv.Server().Stop)
```
