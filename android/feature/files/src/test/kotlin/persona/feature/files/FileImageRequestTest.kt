package persona.feature.files

import android.content.Context
import android.graphics.drawable.AnimatedImageDrawable
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import coil3.BitmapImage
import coil3.DrawableImage
import coil3.ImageLoader
import coil3.asDrawable
import coil3.decode.BitmapFactoryDecoder
import coil3.gif.AnimatedImageDecoder
import coil3.request.SuccessResult
import coil3.size.ScaleDrawable
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import persona.core.contracts.api.SessionFileContent
import java.util.Base64

@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35])
class FileImageRequestTest {
    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val gif = SessionFileContent("/tmp/loop.gif", "loop.gif", mime = "image/gif")
    private val png = SessionFileContent("/tmp/still.png", "still.png", mime = "image/png")

    @Test fun onlyGifAndWebpChooseAnimatedDecoding() {
        assertEquals(FileImageDecode.Animated, fileImageDecode("image/gif", "loop.gif", reduceMotion = false))
        assertEquals(FileImageDecode.Animated, fileImageDecode("image/webp; charset=binary", "loop.webp", reduceMotion = false))
        assertEquals(FileImageDecode.Animated, fileImageDecode(null, "LOOP.GIF", reduceMotion = false))
        assertEquals(FileImageDecode.Static, fileImageDecode("image/png", "still.png", reduceMotion = false))
        assertEquals(FileImageDecode.Static, fileImageDecode("image/jpeg", "still.jpg", reduceMotion = false))
    }

    @Test fun reducedMotionKeepsAnimationFormatsStatic() {
        assertEquals(FileImageDecode.Static, fileImageDecode("image/gif", "loop.gif", reduceMotion = true))
        assertEquals(FileImageDecode.Static, fileImageDecode("image/webp", "loop.webp", reduceMotion = true))
        val still = fileImageRequest(context, gif, GIF_BYTES, reduceMotion = true)
        assertTrue(still.decoderFactory is BitmapFactoryDecoder.Factory)
        // Toggling motion must not return the other decode from Coil's memory cache.
        assertNotEquals(still.memoryCacheKey, fileImageRequest(context, gif, GIF_BYTES, reduceMotion = false).memoryCacheKey)
    }

    @Test fun staticImagesKeepTheDownsamplingDecoder() {
        assertTrue(fileImageRequest(context, png, PNG_BYTES, reduceMotion = false).decoderFactory is BitmapFactoryDecoder.Factory)
    }

    @Test fun anAnimatedGifDecodesIntoAnAnimatedDrawable() = runBlocking {
        val image = decode(fileImageRequest(context, gif, GIF_BYTES, reduceMotion = false))
        assertTrue(image is DrawableImage)
        val drawable = image.asDrawable(context.resources)
        val animated = (drawable as ScaleDrawable).child as AnimatedImageDrawable
        animated.start()
        assertTrue(animated.isRunning)
        animated.stop()
    }

    @Test fun reducedMotionDecodesTheGifsFirstFrameAsABitmap() = runBlocking {
        assertTrue(decode(fileImageRequest(context, gif, GIF_BYTES, reduceMotion = true)) is BitmapImage)
    }

    private suspend fun decode(request: coil3.request.ImageRequest) =
        ImageLoader.Builder(context)
            .components {
                add(BitmapFactoryDecoder.Factory())
                add(AnimatedImageDecoder.Factory())
            }
            .build()
            .run {
                try {
                    val result = execute(request)
                    if (result !is SuccessResult) {
                        throw AssertionError("decode failed: $result", (result as? coil3.request.ErrorResult)?.throwable)
                    }
                    result.image
                } finally {
                    shutdown()
                }
            }

    private companion object {
        val GIF_BYTES = Base64.getDecoder().decode(
            "R0lGODlhAQABAIAAAAAAAP///yH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAAQABAAACAkQBACH5BAAKAAAALAAAAAABAAEAAAICTAEAOw==",
        )
        val PNG_BYTES = Base64.getDecoder().decode(
            "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
        )
    }
}
