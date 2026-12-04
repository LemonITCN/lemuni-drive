# gomobile 生成的绑定（cn.lemonit.lemunidrive.mobile.*、go.*）由本地库按类名、方法名回调，不能混淆或裁剪。
-keep class go.** { *; }
-keep class cn.lemonit.lemunidrive.mobile.** { *; }
-dontwarn go.**
