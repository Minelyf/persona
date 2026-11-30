"""Large image viewer zoom fixtures on the blog conversation (#18225, #18546)."""
import os

HELP = "MOCK_VIEWER_SHAPES=1  Blog conversation ends with tall, wide, and square pictures for ImageViewerZoomTests (#18225)"


def _viewer_shape(mock_shot, w, h, bg, blocks):
    corner = 0.04 * min(w, h) / w, 0.04 * min(w, h) / h
    marks = [(0, 0, corner[0], corner[1], (220, 38, 38)), (1 - corner[0], 0, 1, corner[1], (37, 99, 235)),
             (0, 1 - corner[1], corner[0], 1, (22, 163, 74)), (1 - corner[0], 1 - corner[1], 1, 1, (234, 179, 8))]
    return mock_shot(w, h, bg, (30, 41, 59), blocks + marks, bar_h=0.015 * min(w, h) / h)


def register(d):
    d.help(HELP)
    if not os.environ.get("MOCK_VIEWER_SHAPES"):
        return
    hub = d.hub
    box = (255, 255, 255)
    square = _viewer_shape(
        hub.mock_shot, 1932, 1932, box,
        [(0.03, 0.04, 0.97, 0.47, (241, 237, 229))] + hub._cards(0.07, 0.13, 3, box, x0=0.06, x1=0.94) +
        [(0.06, 0.17, 0.94, 0.24, (169, 84, 64))] + hub._cards(0.28, 0.34, 2, box, x0=0.06, x1=0.94) +
        [(0.06, 0.38, 0.94, 0.44, box), (0.06, 0.48, 0.5, 0.49, (148, 163, 184))],
    )
    tall = _viewer_shape(
        hub.mock_shot, 1000, 4800, (250, 250, 250),
        [(0.06, 0.03 + i * 0.06, 0.94, 0.07 + i * 0.06, (228, 228, 231) if i % 3 else (20, 184, 166)) for i in range(16)],
    )
    wide = _viewer_shape(
        hub.mock_shot, 4800, 1000, (207, 229, 245),
        [(0.0, 0.62, 1, 1, (122, 162, 108))] +
        [(0.05 + i * 0.12, 0.3, 0.1 + i * 0.12, 0.62, (71, 85, 105)) for i in range(8)],
    )
    shapes = [hub.it("user", "text", 2, text="这三张图帮我看一下")]
    for name, pic in (("long-page", (tall, 1000, 4800)), ("banner", (wide, 4800, 1000)), ("architecture", (square, 1932, 1932))):
        shapes += hub.looked("Read", {"file_path": "/Users/me/code/blog/design/%s.png" % name}, "", 2, pic)
    hub.ITEMS[hub.BLOG] = hub.ITEMS[hub.BLOG] + shapes + [
        hub.it("assistant", "text", 1, text="看完了：长图是首页的整页截图，横幅图和架构图都在设计稿里。")
    ]
