use std::{
    collections::BTreeMap,
    fmt::Write,
    io,
    net::{Ipv4Addr, TcpListener},
    sync::Mutex,
    time::{Duration, Instant},
};

use laravel::axum::{Router, routing::get};
use laravel::http::{Next, Request, Response, StatusCode, middleware};

const HTTP_BUCKETS: [f64; 11] = [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0];
type CounterKey = (&'static str, &'static str, &'static str);
type HttpKey = (&'static str, String, u16);

static DOMAIN: Mutex<BTreeMap<CounterKey, u64>> = Mutex::new(BTreeMap::new());
static STORAGE: Mutex<Option<StorageSnapshot>> = Mutex::new(None);
static HTTP: Mutex<BTreeMap<HttpKey, Histogram>> = Mutex::new(BTreeMap::new());

#[derive(Default)]
struct Histogram {
    count: u64,
    sum: f64,
    buckets: [u64; HTTP_BUCKETS.len()],
}

#[derive(laravel::db::FromRow)]
struct StorageSnapshot {
    events: i64,
    pending: i64,
    processing: i64,
    processed: i64,
    failed: i64,
    bytes: i64,
    photo_queue: i64,
    archive_queue: i64,
}

pub async fn sample_storage() -> laravel::Result<()> {
    use laravel::db;
    let snapshot = db::query!(
        r#"
        SELECT (SELECT count(*) FROM event) AS events,
            count(*) FILTER (WHERE status = 'PENDING') AS pending,
            count(*) FILTER (WHERE status = 'PROCESSING') AS processing,
            count(*) FILTER (WHERE status = 'PROCESSED') AS processed,
            count(*) FILTER (WHERE status = 'FAILED') AS failed,
            COALESCE(sum("sizeBytes") FILTER (WHERE status = 'PROCESSED'), 0) AS bytes,
            count(*) FILTER (WHERE status = 'PENDING' AND native_ready_at IS NOT NULL) AS photo_queue,
            (SELECT count(*) FROM download_job WHERE status IN ('DEBOUNCING','QUEUED')) AS archive_queue
        FROM photo
    "#
    )
    .select_one_as()
    .await?;
    *STORAGE.lock().expect("storage metrics lock") = snapshot;
    Ok(())
}

pub fn count(name: &'static str, label: &'static str, value: &'static str, amount: u64) {
    *DOMAIN
        .lock()
        .expect("domain metrics lock")
        .entry((name, label, value))
        .or_default() += amount;
}

#[middleware]
pub async fn security_headers(request: Request, next: Next) -> Response {
    let tls = request.is_secure();
    let mut response = match request.path().trim_end_matches('/') {
        "/broadcasting/auth" | "/_workflow/resume" => Response::new(StatusCode::NOT_FOUND),
        _ => next.run(request).await,
    };
    if tls {
        response = response.with_header(
            "strict-transport-security",
            "max-age=63072000; includeSubDomains; preload",
        );
    }
    response
        .with_header("x-content-type-options", "nosniff")
        .with_header("x-frame-options", "DENY")
        .with_header("x-xss-protection", "1; mode=block")
        .with_header("referrer-policy", "strict-origin-when-cross-origin")
        .with_header("permissions-policy", "camera=(), microphone=(), geolocation=()")
}

#[middleware]
pub async fn measure(request: Request, next: Next) -> Response {
    let route = request
        .current_route()
        .map_or_else(|| "unknown".to_owned(), |route| route.uri().to_string());
    let route = if route.contains("{*") {
        "unknown".to_owned()
    } else {
        route
    };
    let method = match request.method().as_str() {
        "GET" => "GET",
        "POST" => "POST",
        "PUT" => "PUT",
        "DELETE" => "DELETE",
        "PATCH" => "PATCH",
        "HEAD" => "HEAD",
        "OPTIONS" => "OPTIONS",
        _ => "OTHER",
    };
    let started = Instant::now();
    let response = next.run(request).await;
    if !route.ends_with("/stream")
        && response
            .headers()
            .get("content-type")
            .is_none_or(|value| !value.as_bytes().starts_with(b"text/event-stream"))
    {
        let duration = started.elapsed().as_secs_f64();
        let mut metrics = HTTP.lock().expect("HTTP metrics lock");
        let entry = metrics.entry((method, route, response.status().as_u16())).or_default();
        entry.count += 1;
        entry.sum += duration;
        for (limit, total) in HTTP_BUCKETS.iter().zip(&mut entry.buckets) {
            *total += u64::from(duration <= *limit);
        }
    }
    response
}

/// Start the process-local scrape listener. Only local operators can connect.
pub fn start_listener(port: u16) -> io::Result<()> {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, port))?;
    listener.set_nonblocking(true)?;
    let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build()?;
    std::thread::Builder::new()
        .name("pixshar-operations".into())
        .spawn(move || {
            runtime.block_on(async move {
                let router = Router::new()
                    .route("/metrics", get(scrape))
                    .route("/health", get(|| async { "ok" }));
                if let Err(error) = laravel::axum::serve(
                    tokio::net::TcpListener::from_std(listener).expect("operations listener"),
                    router,
                )
                .await
                {
                    tracing::error!(%error, "Pixshar operations listener stopped");
                }
            });
        })?;
    Ok(())
}

async fn scrape() -> ([(&'static str, &'static str); 2], String) {
    let mut body = String::new();
    if let Some(snapshot) = STORAGE.lock().expect("storage metrics lock").as_ref() {
        let _ = writeln!(
            body,
            "# TYPE pixshar_events_total gauge\npixshar_events_total {}",
            snapshot.events
        );
        let _ = writeln!(
            body,
            "# TYPE pixshar_storage_bytes_total gauge\npixshar_storage_bytes_total {}",
            snapshot.bytes
        );
        body.push_str("# TYPE pixshar_photos_by_status gauge\n");
        for (status, count) in [
            ("PENDING", snapshot.pending),
            ("PROCESSING", snapshot.processing),
            ("PROCESSED", snapshot.processed),
            ("FAILED", snapshot.failed),
        ] {
            let _ = writeln!(body, r#"pixshar_photos_by_status{{status="{status}"}} {count}"#);
        }
        body.push_str("# TYPE pixshar_native_queue_depth gauge\n");
        let _ = writeln!(
            body,
            r#"pixshar_native_queue_depth{{queue="photo-resize"}} {}"#,
            snapshot.photo_queue
        );
        let _ = writeln!(
            body,
            r#"pixshar_native_queue_depth{{queue="archive-build"}} {}"#,
            snapshot.archive_queue
        );
    }
    let counters = DOMAIN.lock().expect("domain metrics lock");
    let mut previous = "";
    for ((name, label, value), count) in counters.iter() {
        if *name != previous {
            let _ = writeln!(body, "# TYPE {name} counter");
            previous = name;
        }
        let labels = if label.is_empty() {
            String::new()
        } else {
            format!(r#"{{{label}="{value}"}}"#)
        };
        let _ = writeln!(body, "{name}{labels} {count}");
    }
    drop(counters);
    let requests = HTTP.lock().expect("HTTP metrics lock");
    body.push_str("# TYPE pixshar_http_requests_total counter\n");
    for ((method, route, code), histogram) in requests.iter() {
        let _ = writeln!(
            body,
            r#"pixshar_http_requests_total{{method="{method}",route="{route}",status_code="{code}"}} {}"#,
            histogram.count
        );
    }
    body.push_str("# TYPE pixshar_http_request_duration_seconds histogram\n");
    for ((method, route, code), histogram) in requests.iter() {
        let labels = format!(r#"method="{method}",route="{route}",status_code="{code}""#);
        for (limit, count) in HTTP_BUCKETS.iter().zip(histogram.buckets) {
            let _ = writeln!(
                body,
                r#"pixshar_http_request_duration_seconds_bucket{{{labels},le="{limit}"}} {count}"#
            );
        }
        let _ = writeln!(
            body,
            r#"pixshar_http_request_duration_seconds_bucket{{{labels},le="+Inf"}} {}"#,
            histogram.count
        );
        let _ = writeln!(
            body,
            "pixshar_http_request_duration_seconds_sum{{{labels}}} {}",
            histogram.sum
        );
        let _ = writeln!(
            body,
            "pixshar_http_request_duration_seconds_count{{{labels}}} {}",
            histogram.count
        );
    }
    (
        [
            ("content-type", "text/plain; version=0.0.4; charset=utf-8"),
            ("cache-control", "no-store"),
        ],
        body,
    )
}

pub fn record_worker(queue: &'static str, result: bool, elapsed: Duration) {
    let status = if result { "success" } else { "failure" };
    match queue {
        "photo" => count("pixshar_image_processing_total", "result", status, 1),
        "archive" => count("pixshar_archive_builds_total", "result", status, 1),
        _ => unreachable!("unknown worker queue"),
    }
    tracing::info!(
        queue,
        status,
        seconds = elapsed.as_secs_f64(),
        "Pixshar worker attempt finished"
    );
}
