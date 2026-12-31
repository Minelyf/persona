//! Host-test instrumentation only. Count requests on the calling thread in a separate pass, not in the timings.

use std::alloc::{GlobalAlloc, Layout, System};
use std::cell::Cell;
use std::hint::black_box;
use std::time::Instant;

thread_local! {
    static COUNTS: Cell<Option<(usize, usize)>> = const { Cell::new(None) };
}

fn record(bytes: usize) {
    let _ = COUNTS.try_with(|counts| {
        if let Some((n, total)) = counts.get() {
            counts.set(Some((n.wrapping_add(1), total.wrapping_add(bytes))));
        }
    });
}

struct Counting;

#[global_allocator]
static ALLOCATOR: Counting = Counting;

// SAFETY: forward the original pointers, layouts and sizes unchanged to System. Recording uses only a
// const-initialized, drop-free thread-local cell and cannot allocate or unwind, including during thread teardown.
unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        record(layout.size());
        unsafe { System.alloc(layout) }
    }

    unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
        record(layout.size());
        unsafe { System.alloc_zeroed(layout) }
    }

    unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, size: usize) -> *mut u8 {
        record(size);
        unsafe { System.realloc(ptr, layout, size) }
    }

    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        unsafe { System.dealloc(ptr, layout) }
    }
}

enum Pass {
    Warm,
    Time,
    Count,
}

pub(super) struct Meter {
    pass: Pass,
    ns: Vec<u64>,
    calls: usize,
    bytes: usize,
}

impl Meter {
    // Inputs and correctness checks stay outside this span. Keep the output alive through the stop time.
    pub(super) fn run<T>(&mut self, work: impl FnOnce() -> T) -> T {
        match self.pass {
            Pass::Warm => black_box(work()),
            Pass::Time => {
                let start = Instant::now();
                let result = black_box(work());
                self.ns.push(start.elapsed().as_nanos() as u64);
                result
            }
            Pass::Count => {
                COUNTS.set(Some((0, 0)));
                let result = black_box(work());
                let (calls, bytes) = COUNTS.take().unwrap();
                self.calls += calls;
                self.bytes += bytes;
                result
            }
        }
    }
}

pub(super) const SAMPLES: usize = 1_000;

pub(super) fn bench(name: &str, n: usize, mut sample: impl FnMut(usize, &mut Meter)) {
    let mut meter = Meter {
        pass: Pass::Warm,
        ns: Vec::with_capacity(n),
        calls: 0,
        bytes: 0,
    };
    for (pass, count) in [(Pass::Warm, 100), (Pass::Time, n), (Pass::Count, n)] {
        meter.pass = pass;
        for i in 0..count {
            sample(i, &mut meter);
        }
    }
    assert_eq!(meter.ns.len(), n);
    if std::env::var_os("PERSONA_BENCH_RAW").is_some() {
        println!("raw_ns,{name},{:?}", meter.ns);
    }
    meter.ns.sort_unstable();
    let mean = meter.ns.iter().sum::<u64>() as f64 / n as f64 / 1_000.0;
    let percentile = |p: usize| meter.ns[(n * p).div_ceil(100) - 1] as f64 / 1_000.0;
    println!(
        "{name},{n},{mean:.3},{:.3},{:.3},{:.2},{:.2}",
        percentile(50),
        percentile(99),
        meter.calls as f64 / n as f64,
        meter.bytes as f64 / n as f64
    );
}
