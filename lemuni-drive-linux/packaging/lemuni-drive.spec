# LemuniDrive Linux 图形客户端的 RPM 描述。只打包 scripts/build-linux-gui.sh 组装好的文件，不在这里编译：
# rpmbuild -bb --target <架构> --define "_topdir <目录>" --define "lmd_root <组装目录>" lemuni-drive.spec
# @VERSION@ 由构建脚本替换（RPM 版本号不能带 -，预发布后缀写成 ~，例如 0.2.0~beta.1）。

Name:           lemuni-drive
Version:        @VERSION@
Release:        1
Summary:        One client for all your storage
License:        MIT
URL:            https://github.com/LemonITCN/lemuni-drive
# 依赖手写：界面只链接 GTK 4；内核 lemuni-drive-core 是静态链接的 Go 程序；内嵌登录页辅助程序按需加载 WebKitGTK
AutoReqProv:    no
Requires:       gtk4 >= 4.6
Recommends:     fuse3
Recommends:     (webkitgtk6.0 or webkit2gtk4.1)

%global debug_package %{nil}
%global _build_id_links none
%global __os_install_post %{nil}

%description
LemuniDrive brings cloud drives, object storage, WebDAV, SFTP and local
folders into one tree: browse, search, copy across storages, schedule sync
and backup jobs, mount any storage as a local folder, and give AI clients
precisely scoped access over MCP.

%install
mkdir -p %{buildroot}
cp -a %{lmd_root}/. %{buildroot}/

%files
/opt/lemuni-drive
/usr/bin/lemuni-drive
/usr/bin/LemuniDrive
/usr/share/applications/cn.lemonit.LemuniDrive.desktop
/usr/share/metainfo/cn.lemonit.LemuniDrive.metainfo.xml
/usr/share/icons/hicolor/*/apps/cn.lemonit.LemuniDrive.*
%license /usr/share/doc/lemuni-drive/copyright
