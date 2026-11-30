package persona.feature.files

import android.content.Context
import coil3.ImageLoader
import coil3.decode.BitmapFactoryDecoder
import coil3.decode.Decoder
import coil3.fetch.SourceFetchResult
import coil3.gif.AnimatedImageDecoder
import coil3.request.ImageRequest
import coil3.request.Options
import persona.core.contracts.api.SessionFileContent

/** How the preview decodes a whole picture. */
internal enum class FileImageDecode {
    /** One downsampled frame: static images, and animation formats when motion is reduced. */
    Static,

    /** Frames from Android's ImageDecoder; static WebP still falls back to [Static]. */
    Animated,
}

/**
 * Only GIF and WebP can animate here. This deliberately does not infer from everything Coil can decode: file previews
 * keep their old downsampling decoder unless the format can benefit, and reduced motion always keeps the first frame.
 */
internal fun fileImageDecode(mime: String?, name: String, reduceMotion: Boolean): FileImageDecode {
    if (reduceMotion) return FileImageDecode.Static
    val type = mime.orEmpty().substringBefore(';').trim().lowercase()
    val extension = FilesPaths.extension(name)
    return if (type == "image/gif" || type == "image/webp" || extension == "gif" || extension == "webp") {
        FileImageDecode.Animated
    } else {
        FileImageDecode.Static
    }
}

/** A request for one preview image, with the decoder chosen before Coil fetches or decodes anything. */
internal fun fileImageRequest(context: Context, file: SessionFileContent, data: Any, reduceMotion: Boolean): ImageRequest {
    val decode = fileImageDecode(file.mime, file.name, reduceMotion)
    return ImageRequest.Builder(context)
        .data(data)
        .memoryCacheKey("files-image:${file.path}:${file.size}:${file.revision.orEmpty()}:${decode.name}")
        .decoderFactory(
            when (decode) {
                FileImageDecode.Static -> BitmapFactoryDecoder.Factory()
                FileImageDecode.Animated -> AnimatedThenBitmapDecoderFactory
            },
        )
        .build()
}

/**
 * AnimatedImageDecoder only claims moving GIF/WebP/HEIF sources. A static WebP therefore falls through to the same
 * BitmapFactory decoder as other still pictures, without an open-ended decoder search.
 */
private object AnimatedThenBitmapDecoderFactory : Decoder.Factory {
    private val animated = AnimatedImageDecoder.Factory()
    private val bitmap = BitmapFactoryDecoder.Factory()

    override fun create(result: SourceFetchResult, options: Options, imageLoader: ImageLoader): Decoder? =
        animated.create(result, options, imageLoader) ?: bitmap.create(result, options, imageLoader)
}
