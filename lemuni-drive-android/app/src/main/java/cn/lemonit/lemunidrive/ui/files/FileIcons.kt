package cn.lemonit.lemunidrive.ui.files

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Archive
import androidx.compose.material.icons.outlined.AudioFile
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.PictureAsPdf
import androidx.compose.material.icons.outlined.Storage
import androidx.compose.material.icons.outlined.VideoFile
import androidx.compose.ui.graphics.vector.ImageVector
import cn.lemonit.lemunidrive.core.Entry
import cn.lemonit.lemunidrive.logic.FileKind
import cn.lemonit.lemunidrive.logic.FileKinds

/** 条目图标：存储按驱动分组，文件按预览类别。 */
fun fileIcon(e: Entry): ImageVector = when {
    e.kind == "remote" -> Icons.Outlined.Dns
    e.kind == "storage" -> when (e.driver) {
        "baidu", "aliyundrive", "lemuni" -> Icons.Outlined.Cloud
        "s3", "oss", "cos" -> Icons.Outlined.Cloud
        else -> Icons.Outlined.Storage
    }
    else -> kindIcon(FileKinds.of(e.name, e.mime, e.isDir))
}

@Suppress("DEPRECATION")
fun kindIcon(k: FileKind): ImageVector = when (k) {
    FileKind.DIR -> Icons.Outlined.Folder
    FileKind.IMAGE -> Icons.Outlined.Image
    FileKind.VIDEO -> Icons.Outlined.VideoFile
    FileKind.AUDIO -> Icons.Outlined.AudioFile
    FileKind.PDF -> Icons.Outlined.PictureAsPdf
    FileKind.TEXT -> Icons.Outlined.Description
    FileKind.ARCHIVE -> Icons.Outlined.Archive
    FileKind.OTHER -> Icons.Outlined.InsertDriveFile
}
