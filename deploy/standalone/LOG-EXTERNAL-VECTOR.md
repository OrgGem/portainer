# Điều khiển Vector có sẵn qua Portainer Agent

Global Admin mở **Log mappings → Collectors → Connect external Vector** để kết nối một Vector đang chạy trên Docker Standalone Linux. Vector có thể chạy chung container với Agent hoặc trong container riêng trên cùng host. Portainer dùng kết nối Docker hiện có qua Agent. Không cần mở cổng quản trị Vector hoặc nhập mật khẩu Docker riêng.

Mỗi Docker daemon chỉ có một collector cho các stack và container. Nếu host đã dùng Managed Vector, dừng các rule và lịch đồng bộ, xử lý khóa Elasticsearch, xác nhận cấu hình trống rồi gỡ đăng ký theo [hướng dẫn Managed Vector](LOG-AGENT.md) trước khi chuyển. Với Docker Local dùng Unix socket, cần bật `PORTAINER_VECTOR_HOT_RELOAD` cho environment và không dùng thư mục log của luồng Local cũ. Agent Docker thông thường luôn dùng hot reload khi kết nối External.

## Chuẩn bị Vector đang có

1. Sao lưu cấu hình hiện tại. Chọn một container tin cậy có PID namespace riêng, một tiến trình Vector, `/bin/sh`, `vector` trong PATH và các tiện ích chuẩn như trong image Alpine của Vector 0.63.0. Image dùng cho các helper cũng phải có các tiện ích này. Dùng UID 0 bên trong container để đọc file riêng có quyền 0600. Docker rootless vẫn ánh xạ UID trên máy chủ.
2. Bố trí mount theo bảng. Dùng thư mục riêng cho từng mục, tránh trùng hoặc lồng vào nhau. Nếu Agent và Vector tách riêng, chọn container Vector trong Portainer. Agent có thể dùng chung các volume ở chế độ chỉ đọc. Docker API tạo helper trên cùng host để ghi cấu hình và đọc xác nhận.
3. Dùng nội dung [managed.json ban đầu](external-vector/managed.json) cho file `/config/managed.json` riêng. Mẫu cũng có ở **Prepare an external Vector**. Khi đã kết nối thành công, không ghi lại file mẫu mỗi lần khởi động. Giữ `data_dir` là `/var/lib/vector` và timezone UTC ngay từ lần đầu để Vector chấp nhận reload.
4. Chạy `vector --config /config/managed.json`. Có thể giữ pipeline khác trong file riêng bằng lệnh `vector --config /etc/vector/custom.yaml --config /config/managed.json`. Tắt watch config, dùng đường dẫn tuyệt đối tường minh và tránh trùng tên component, cổng metrics hoặc tham số toàn cục. Không để pipeline riêng dùng wildcard nhận tất cả nguồn nếu cần tách biệt dữ liệu.

| Đường dẫn trong container | Quyền | Mục đích |
| --- | --- | --- |
| `/var/run/docker.sock` | Mount socket của Docker host | Đọc stdout và stderr của nguồn đã duyệt |
| `/config` | Khuyến nghị chỉ đọc với Vector, helper phải ghi được | Thư mục chứa `managed.json` và file khóa Elasticsearch |
| `/var/lib/vector` | Đọc ghi | Hàng đợi, file xác nhận và dấu nhận dạng tiến trình |
| `/exports` | Đọc ghi, riêng chế độ Host worker dùng chỉ đọc | File log, tra cứu archive và đồng bộ theo ngày |

Ba thư mục dùng Docker volume hoặc bind mount trỏ đến thư mục chuyên dụng, ví dụ `/srv/observability/vector/config`. Không mount một file riêng lẻ lên `/config/managed.json`. Portainer thay file bằng thao tác đổi tên trong cùng thư mục. Tránh bind thư mục hệ thống hoặc dùng volume subpath. Nếu bật Host storage worker, chuẩn bị worker và nhãn tương ứng theo [chính sách lưu trữ](LOG-VECTOR-11H.md).

Docker socket cấp quyền quản trị host ngay cả khi mount chỉ đọc. Chỉ dùng image, host và pipeline tin cậy. Tránh dùng chung các mount riêng với ứng dụng hoặc cấp quyền Docker trực tiếp cho người không quản trị. Khi đã đăng ký, Portainer bảo vệ container và tài nguyên dùng chung khỏi các thao tác Docker bị hạn chế trong environment đó. Quyền trực tiếp trên Docker host và các đường truy cập khác phải do quản trị viên kiểm soát.

## Hai mẫu triển khai

Trong [external-vector](external-vector/) có hai phương án dành cho host mới. Chạy một trong hai phương án từ thư mục này. Dịch vụ seed chỉ khởi tạo khi file chưa có. Thư mục cấu hình, dữ liệu và log nằm trên ba volume khác nhau.

### Agent hiện có và Vector riêng

```sh
docker compose config --quiet
docker compose up -d
```

Nếu cần lưu log lên host, thay dòng `- exports:/exports` trong compose.yaml bằng `- /srv/observability/vector/exports:/exports` trước khi chạy. Tạo thư mục đích với quyền phù hợp.

### Agent và Vector trong cùng container

Mẫu này tạo Agent mới. Kiểm tra xung đột cổng với Agent đang có trước khi dùng. Mặc định chỉ bind cổng 9001 lên loopback. Khi Portainer Server chạy từ máy khác, đặt `AGENT_BIND_IP` bằng IP nội bộ của host và chỉ cho phép kết nối từ Server. Có thể đặt `AGENT_PORT`, `AGENT_IMAGE` hoặc `VECTOR_IMAGE` trước khi build. Mặc định là Agent 2.45.5 và Vector 0.63.0 Alpine. Chọn image Agent tùy chỉnh nếu cần các tính năng bổ sung của bản fork.

```sh
docker compose -f compose.yaml -f compose.agent.yaml config --quiet
docker compose -f compose.yaml -f compose.agent.yaml up -d --build
```

Kết nối Agent trong **Environments**, sau đó chọn container của service **collector**. Script khởi động chạy Agent và Vector trong cùng container. Nếu riêng tiến trình Vector thoát, script thử chạy lại sau 5 giây. Dùng cách này cho môi trường mới hoặc tự tích hợp lệnh chạy Vector vào supervisor đang dùng. Kiểm tra lại các mount và biến dành riêng cho Agent khi thay đổi image, đặc biệt trên host có Docker data root tùy chỉnh.

## Kết nối và sử dụng

1. Chọn **Docker environment → Connect external Vector**, chọn **Vector container** và nhập **Connection name**. Kiểm tra Docker ID và các mount do Docker cung cấp. Các đường dẫn trên host được tự nhận diện để tránh nhập sai.
2. Chọn **Check connection**. Portainer kiểm tra tiến trình, quyền truy cập, mount và file khởi tạo. Bước này không thay đổi pipeline. Với một file có cấu hình khác, di chuyển pipeline của bạn sang file riêng trước khi kết nối.
3. Chọn **Connect Vector**. Portainer đối chiếu lại host, container và checksum, chạy Vector validate, cập nhật file và gửi SIGHUP tới đúng tiến trình Vector. **Synced** yêu cầu file khớp và ACK mang đúng revision, mã thao tác và bộ đếm reload của tiến trình. Xác nhận ghi thành công đến từng đích cần kiểm tra tại đích.
4. Dùng **Stack / Container → Log export** để chọn nguồn, parser, mapping, bộ lọc và xem trước. Các luồng [Host](LOG-MAPPINGS.md), [S3](LOG-S3.md), Loki và [Elasticsearch](LOG-ELASTICSEARCH.md) dùng chung cơ chế tạo rule hiện có. Các đích cần thiết lập riêng theo environment. **View logs** đọc file Host, [đồng bộ hàng ngày](LOG-DAILY.md) dùng cùng mount lưu trữ.
5. **Sync configuration** xác minh và áp dụng lại. **Pause log routes** nạp cấu hình Portainer không đọc log ứng dụng. **Resume log routes** nạp lại các rule đã duyệt. Agent, container và các pipeline riêng vẫn chạy. Các sự kiện trong lúc tạm dừng không được phát lại tự động.

## Ngắt kết nối và khôi phục

- Dừng các rule, tắt lịch đồng bộ và gỡ khóa Elasticsearch đã cấu hình. Đợi xác nhận rồi chọn **Disconnect Vector**. Container, image, cấu hình trống đã xác nhận, log và các volume vẫn còn trên Docker host. Có thể kết nối lại với file trống này.
- Đổi image, mạng, biến môi trường, thư mục hoặc chính sách restart bằng công cụ triển khai của bạn. Nếu tạo lại container, Docker ID thay đổi. Hãy ngắt kết nối trước và chọn lại ID mới sau đó. Nếu container cũ đã mất, dừng rule và lịch, ngắt đăng ký cũ, thu hồi khóa và dọn file khóa cùng cấu hình cũ trên volume trước khi sử dụng lại.
- Nếu có thay đổi ngoài Portainer trong file được quản lý, hệ thống từ chối ghi đè. Khôi phục nội dung file đã xác nhận rồi chọn **Sync configuration**. Kiểm tra log Vector nếu bị từ chối reload, bao gồm xung đột với pipeline riêng hoặc cổng nội bộ `127.0.0.1:18687`.
- Nếu mất kết nối, cấu hình cuối cùng có thể tiếp tục xuất log. **Pending stop** hoặc lỗi xác nhận có nghĩa là việc dừng chưa được chứng minh. Khôi phục kết nối và kiểm tra ACK trước khi coi việc thu hồi đã xong. Nếu cần dừng khẩn cấp trong lúc mất liên lạc, quản trị viên phải xử lý tại host. Portainer không dừng hoặc xóa container được quản lý bên ngoài.

Bài kiểm thử [log_external_smoke.py](tests/log_external_smoke.py) dùng một Docker daemon thử nghiệm trống, không chạy trên host sản xuất.
