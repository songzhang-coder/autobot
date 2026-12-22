//! v2-node 客户端传输层（M3.2）。
//!
//! - [`Transport`]：帧收发抽象（握手/心跳/会话循环只依赖它）；
//! - [`WsTransport`]：真实出站 WebSocket（tokio + tokio-tungstenite），独立线程运行小 runtime；
//! - [`WsConnector`]：按 `NodeConfig` 读取 token 并建立连接。
//!
//! token 只放在 `Authorization: Bearer` 请求头里，不写入日志/错误文本。

use std::sync::mpsc;
use std::sync::Arc;
use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use rustls::ClientConfig;
use tokio::sync::mpsc as tokio_mpsc;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::header::AUTHORIZATION;
use tokio_tungstenite::tungstenite::http::Request;
use tokio_tungstenite::tungstenite::protocol::CloseFrame;
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::Connector;

use crate::v2bot::config::NodeConfig;

use super::client::{resolve_token, NodeConnector, NodeError};
use super::tls::{
    build_client_config, guard_transport, normalize_mode, tls_connect_error, TLS_MODE_OFF,
};

/// 帧传输抽象：同步接口，便于用内存双工注入测试。
pub trait Transport: Send {
    /// 发送一条文本帧（完整 JSON 信封）。
    fn send_text(&mut self, text: String) -> Result<(), NodeError>;
    /// 在 timeout 内读取一帧：Ok(Some) 为文本；Ok(None) 为超时；Err(Closed) 为对端关闭/断线。
    fn recv_text(&mut self, timeout: Duration) -> Result<Option<String>, NodeError>;
    /// 发送关闭帧并结束连接（幂等，忽略错误）。
    fn close(&mut self, code: u16, reason: &str);
}

enum Cmd {
    Text(String),
    Close(u16, String),
}

enum InFrame {
    Text(String),
    Closed(Option<u16>, String),
}

/// 真实 WebSocket 传输：后台线程持有一个 current-thread tokio runtime。
pub struct WsTransport {
    cmd_tx: tokio_mpsc::UnboundedSender<Cmd>,
    in_rx: mpsc::Receiver<InFrame>,
    closed: bool,
}

fn build_request(url: &str, token: &str) -> Result<Request<()>, NodeError> {
    let mut req = url
        .into_client_request()
        .map_err(|err| NodeError::Transport(format!("invalid node url: {err}")))?;
    let value = format!("Bearer {token}");
    let header = value
        .parse()
        .map_err(|_| NodeError::Transport("invalid node token header".to_string()))?;
    req.headers_mut().insert(AUTHORIZATION, header);
    Ok(req)
}

impl WsTransport {
    /// 连接 `url`（无 TLS，兼容旧调用），带 `Authorization: Bearer <token>`。
    pub fn connect(url: &str, token: &str, connect_timeout: Duration) -> Result<Self, NodeError> {
        Self::connect_with_tls(url, token, connect_timeout, None, TLS_MODE_OFF)
    }

    /// M5.3 / S1：连接 `url`；`tls` 为 `Some` 时用 rustls 建立 `wss://`（校验 CA + 出示客户端证书）。
    ///
    /// `mode=required` 时非回环明文 `ws://` 在发起连接前即返回 `insecure_transport`。
    pub fn connect_with_tls(
        url: &str,
        token: &str,
        connect_timeout: Duration,
        tls: Option<Arc<ClientConfig>>,
        mode: &str,
    ) -> Result<Self, NodeError> {
        guard_transport(url, normalize_mode(mode))?;
        let request = build_request(url, token)?;
        let (cmd_tx, mut cmd_rx) = tokio_mpsc::unbounded_channel::<Cmd>();
        let (in_tx, in_rx) = mpsc::channel::<InFrame>();
        let (ready_tx, ready_rx) = mpsc::channel::<Result<(), NodeError>>();
        std::thread::Builder::new()
            .name("v2-node-ws".to_string())
            .spawn(move || {
                let rt = match tokio::runtime::Builder::new_current_thread()
                    .enable_all()
                    .build()
                {
                    Ok(rt) => rt,
                    Err(err) => {
                        let _ = ready_tx.send(Err(NodeError::Transport(format!(
                            "runtime init failed: {err}"
                        ))));
                        return;
                    }
                };
                rt.block_on(async move {
                    let connector = tls.map(Connector::Rustls);
                    let connected = tokio::time::timeout(
                        connect_timeout,
                        tokio_tungstenite::connect_async_tls_with_config(
                            request, None, false, connector,
                        ),
                    )
                    .await;
                    let ws = match connected {
                        Err(_) => {
                            let _ = ready_tx.send(Err(NodeError::Transport(
                                "connect timeout".to_string(),
                            )));
                            return;
                        }
                        Ok(Err(err)) => {
                            let _ = ready_tx.send(Err(tls_connect_error(&format!(
                                "connect failed: {err}"
                            ))));
                            return;
                        }
                        Ok(Ok((ws, _resp))) => ws,
                    };
                    if ready_tx.send(Ok(())).is_err() {
                        return;
                    }
                    let (mut write, mut read) = ws.split();
                    loop {
                        tokio::select! {
                            cmd = cmd_rx.recv() => {
                                match cmd {
                                    Some(Cmd::Text(text)) => {
                                        if write.send(Message::Text(text.into())).await.is_err() {
                                            let _ = in_tx.send(InFrame::Closed(None, "write failed".to_string()));
                                            break;
                                        }
                                    }
                                    Some(Cmd::Close(code, reason)) => {
                                        let frame = CloseFrame {
                                            code: code.into(),
                                            reason: reason.clone().into(),
                                        };
                                        let _ = write.send(Message::Close(Some(frame))).await;
                                        let _ = in_tx.send(InFrame::Closed(Some(code), reason));
                                        break;
                                    }
                                    None => break,
                                }
                            }
                            incoming = read.next() => {
                                match incoming {
                                    Some(Ok(Message::Text(text))) => {
                                        let _ = in_tx.send(InFrame::Text(text.as_str().to_string()));
                                    }
                                    Some(Ok(Message::Binary(_))) => {}
                                    Some(Ok(Message::Close(frame))) => {
                                        let (code, reason) = match frame {
                                            Some(f) => (Some(u16::from(f.code)), f.reason.as_str().to_string()),
                                            None => (None, String::new()),
                                        };
                                        let _ = in_tx.send(InFrame::Closed(code, reason));
                                        break;
                                    }
                                    Some(Ok(_)) => {}
                                    Some(Err(err)) => {
                                        let _ = in_tx.send(InFrame::Closed(None, format!("read failed: {err}")));
                                        break;
                                    }
                                    None => {
                                        let _ = in_tx.send(InFrame::Closed(None, "closed".to_string()));
                                        break;
                                    }
                                }
                            }
                        }
                    }
                });
            })
            .map_err(|err| NodeError::Transport(format!("spawn ws thread failed: {err}")))?;
        let wait = connect_timeout + Duration::from_secs(5);
        match ready_rx.recv_timeout(wait) {
            Ok(Ok(())) => Ok(Self {
                cmd_tx,
                in_rx,
                closed: false,
            }),
            Ok(Err(err)) => Err(err),
            Err(_) => Err(NodeError::Transport(
                "connect thread did not respond".to_string(),
            )),
        }
    }
}

impl Transport for WsTransport {
    fn send_text(&mut self, text: String) -> Result<(), NodeError> {
        if self.closed {
            return Err(NodeError::Closed {
                code: None,
                reason: "closed".to_string(),
            });
        }
        self.cmd_tx
            .send(Cmd::Text(text))
            .map_err(|_| NodeError::Closed {
                code: None,
                reason: "closed".to_string(),
            })
    }

    fn recv_text(&mut self, timeout: Duration) -> Result<Option<String>, NodeError> {
        match self.in_rx.recv_timeout(timeout) {
            Ok(InFrame::Text(text)) => Ok(Some(text)),
            Ok(InFrame::Closed(code, reason)) => {
                self.closed = true;
                Err(NodeError::Closed { code, reason })
            }
            Err(mpsc::RecvTimeoutError::Timeout) => Ok(None),
            Err(mpsc::RecvTimeoutError::Disconnected) => {
                self.closed = true;
                Err(NodeError::Closed {
                    code: None,
                    reason: "closed".to_string(),
                })
            }
        }
    }

    fn close(&mut self, code: u16, reason: &str) {
        if self.closed {
            return;
        }
        self.closed = true;
        let _ = self.cmd_tx.send(Cmd::Close(code, reason.to_string()));
    }
}

/// 真实连接器：从 node 配置读取 token（env → 0600 文件）并建立 WS 连接。
#[derive(Debug, Default, Clone, Copy)]
pub struct WsConnector;

impl NodeConnector for WsConnector {
    fn connect(&mut self, cfg: &NodeConfig) -> Result<Box<dyn Transport>, NodeError> {
        let mode = normalize_mode(&cfg.tls.mode);
        guard_transport(&cfg.url, mode)?;
        let token = resolve_token(cfg)?.ok_or_else(|| {
            NodeError::Token(format!(
                "node token is not configured (set {} or node.tokenFile)",
                cfg.token_env
            ))
        })?;
        // M5.3 / S1：wss:// 强制校验服务端证书（caFile）+ 客户端证书，不提供跳过校验开关。
        let tls = if cfg.url.trim().to_ascii_lowercase().starts_with("wss://") {
            Some(Arc::new(build_client_config(&cfg.tls)?))
        } else {
            None
        };
        let transport =
            WsTransport::connect_with_tls(&cfg.url, &token, Duration::from_secs(10), tls, mode)?;
        Ok(Box::new(transport))
    }
}
