config/default 安装 CRD、RBAC 和 planning-only 单副本。仅用于隔离环境。设备模式见 config/device，挂载稳定目录而非 socket inode，禁止删除存活进程的锁文件。先创建目录并加载本地镜像，再应用配置。
