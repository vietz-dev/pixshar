use std::process::ExitCode;

// mimalloc handles a server's many small, short-lived allocations across threads faster than the system allocator...
#[global_allocator]
static GLOBAL: mimalloc::MiMalloc = mimalloc::MiMalloc;

fn main() -> ExitCode {
    if matches!(
        std::env::args().nth(1).as_deref(),
        None | Some("serve" | "pixshar:work")
    ) && let Ok(port) = std::env::var("PIXSHAR_METRICS_PORT")
        && !port.is_empty()
        && let Err(error) = port
            .parse::<u16>()
            .map_err(std::io::Error::other)
            .and_then(app::start_operations)
    {
        eprintln!("Pixshar operations listener: {error}");
        return ExitCode::FAILURE;
    }
    app::configure().run()
}
