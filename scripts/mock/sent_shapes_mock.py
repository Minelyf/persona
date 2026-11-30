"""Sent photo hit-area fixtures on the blog conversation (#18234, #18546)."""
import os

HELP = "MOCK_SENT_SHAPES=1  Blog conversation ends with tall, wide, and square sent photos for SentPhotoHitAreaTests (#18234)"
SENT_SHAPE_COLORS = {"tall": (13, 148, 136), "wide": (37, 99, 235), "square": (234, 88, 12)}


def register(d):
    d.help(HELP)
    if not os.environ.get("MOCK_SENT_SHAPES"):
        return
    hub = d.hub
    white, ink = (255, 255, 255), (30, 41, 59)
    tall = hub.mock_shot(
        1000, 4800, SENT_SHAPE_COLORS["tall"], ink,
        [(0.08, y, 0.92, y + 0.03, white) for y in (0.05, 0.12, 0.19, 0.26, 0.33, 0.41, 0.56, 0.63, 0.7, 0.77, 0.84, 0.91)],
        bar_h=0.02,
    )
    wide = hub.mock_shot(
        4800, 1000, SENT_SHAPE_COLORS["wide"], ink,
        [(0.0, 0.8, 1, 1, (22, 163, 74)), (0.88, 0.12, 0.92, 0.3, (250, 204, 21))] +
        [(x, 0.35, x + 0.03, 0.8, white) for x in (0.06, 0.18, 0.3, 0.42, 0.55, 0.67, 0.79)],
        bar_h=0.06,
    )
    square = hub.mock_shot(
        1932, 1932, SENT_SHAPE_COLORS["square"], ink,
        hub._cards(0.12, 0.36, 3, white) + hub._cards(0.64, 0.88, 2, white) + [(0.06, 0.42, 0.3, 0.58, white)],
        bar_h=0.06,
    )
    sent = []
    for n, (pic, w, h, words) in enumerate(((tall, 1000, 4800, "首页的整页长截图"),
                                            (wide, 4800, 1000, "顶部横幅"),
                                            (square, 1932, 1932, "架构图"))):
        sent += [hub.it("user", "text", 3 - n, text=words),
                 hub.it("user", "image", 3 - n, image={"mime": "image/png", "data": pic, "width": w, "height": h})]
    hub.ITEMS[hub.BLOG] = hub.ITEMS[hub.BLOG] + sent + [
        hub.it("assistant", "text", 0, text="三张图都收到了：长截图是首页整页，横幅放在顶部，架构图我放进文档。")
    ]
