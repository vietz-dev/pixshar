use std::{
    collections::HashMap,
    net::{IpAddr, Ipv4Addr, Ipv6Addr},
    sync::Mutex,
    time::{Duration, Instant},
};

use laravel::{
    container::singleton,
    http::{Next, Request, Response, StatusCode, middleware},
};

#[derive(Default)]
struct AuthLimits(Mutex<Windows>);

#[singleton]
async fn auth_limits() -> laravel::Result<AuthLimits> {
    Ok(AuthLimits::default())
}

#[derive(Default)]
struct Windows {
    buckets: HashMap<(IpAddr, String), Bucket>,
    next_cleanup: Option<Instant>,
}

struct Bucket {
    count: u16,
    expires: Instant,
}

impl Windows {
    fn retry_after(&mut self, client: IpAddr, path: &str, now: Instant) -> Option<Duration> {
        if self.next_cleanup.is_none_or(|at| now >= at) {
            self.buckets.retain(|_, bucket| bucket.expires > now);
            self.next_cleanup = Some(now + Duration::from_secs(10));
        }
        let (max, seconds) = rule(path);
        let window = Duration::from_secs(seconds);
        let key = (client_network(client), path.to_owned());
        if self.buckets.len() >= 100_000 && !self.buckets.contains_key(&key) {
            return Some(window);
        }
        let bucket = self.buckets.entry(key).or_insert(Bucket { count: 0, expires: now });
        if now >= bucket.expires {
            bucket.count = 0;
        }
        if bucket.count >= max {
            return Some(bucket.expires - now);
        }
        bucket.count += 1;
        bucket.expires = now + window;
        None
    }
}

fn rule(path: &str) -> (u16, u64) {
    if ["/sign-in", "/sign-up", "/change-password", "/change-email"]
        .iter()
        .any(|prefix| path.starts_with(prefix))
    {
        (3, 10)
    } else if path.starts_with("/forget-password")
        || matches!(
            path,
            "/request-password-reset"
                | "/send-verification-email"
                | "/email-otp/send-verification-otp"
                | "/email-otp/request-password-reset"
        )
    {
        (3, 60)
    } else {
        (1000, 10)
    }
}

fn client_network(ip: IpAddr) -> IpAddr {
    match ip.to_canonical() {
        address if address.is_loopback() => Ipv4Addr::LOCALHOST.into(),
        IpAddr::V6(address) => {
            let subnet = u128::from(address) & (u128::MAX << 64);
            Ipv6Addr::from(subnet).into()
        }
        address => address,
    }
}

#[middleware]
pub async fn limit(request: Request, next: Next) -> laravel::Result<Response> {
    let path = request.path();
    if let Some(path) = path
        .strip_prefix("/api/auth")
        .filter(|path| path.is_empty() || path.starts_with('/'))
    {
        let limits = laravel::resolve::<AuthLimits>().await?;
        let delay = limits.0.lock().expect("auth rate-limit lock").retry_after(
            request.ip(),
            path.trim_end_matches('/'),
            Instant::now(),
        );
        if let Some(delay) = delay {
            let seconds = delay.as_nanos().div_ceil(1_000_000_000);
            return Ok(Response::new((
                StatusCode::TOO_MANY_REQUESTS,
                r#"{"message":"Too many requests. Please try again later."}"#,
            ))
            .with_header("content-type", "application/octet-stream")
            .with_header("x-retry-after", seconds.to_string()));
        }
    }
    Ok(next.run(request).await)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn auth_windows_are_independent_and_expire_after_last_admission() {
        let mut windows = Windows::default();
        let now = Instant::now();
        let client = "2001:db8:31:1::a".parse().unwrap();
        let same_subnet = "2001:db8:31:1::b".parse().unwrap();
        let different_subnet = "2001:db8:31:2::a".parse().unwrap();
        for _ in 0..1000 {
            assert_eq!(windows.retry_after(client, "/verify-password", now), None);
        }
        assert_eq!(
            windows.retry_after(client, "/verify-password", now),
            Some(Duration::from_secs(10))
        );
        let last = now + Duration::from_secs(2);
        for at in [now, now, last] {
            assert_eq!(windows.retry_after(client, "/change-password", at), None);
        }
        assert_eq!(
            windows.retry_after(same_subnet, "/change-password", now + Duration::from_secs(11)),
            Some(Duration::from_secs(1))
        );
        assert_eq!(windows.retry_after(different_subnet, "/change-password", last), None);
        assert_eq!(
            windows.retry_after(client, "/change-password", last + Duration::from_secs(10)),
            None
        );
        assert_eq!(rule("/request-password-reset"), (3, 60));
    }
}
