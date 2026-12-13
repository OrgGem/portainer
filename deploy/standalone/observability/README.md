# Tìm log qua Loki và Grafana

Áp dụng cho Docker Standalone local. Luồng tìm kiếm chỉ nhận log mới sau khi bật. [Host và S3](../LOG-MAPPINGS.md) giữ bản lưu theo chính sách riêng. Thao tác **Export now** không đẩy lịch sử vào Loki.

## Chạy thử với dữ liệu mẫu

Chạy từ gốc repo trên Linux. Dùng riêng cổng loopback 3100 và 3300 của máy chạy Docker. Bản Compose này dành cho thử nghiệm trên máy cá nhân, Grafana cho phép xem ẩn danh, Loki nhận tenant qua header và dữ liệu mẫu được giữ 7 ngày. Chỉ dùng log giả. Không mở các cổng ra mạng công cộng.

```bash
docker compose -f deploy/standalone/observability/compose.review.yaml up -d
curl -fsS http://127.0.0.1:3100/ready
curl -fsS http://127.0.0.1:3300/api/health
```

Chờ Loki khởi tạo nếu trả về 503. Khi **Portainer và Vector chạy bằng binary trên cùng máy**, đặt hai biến trước khi chạy Portainer. Thay đường dẫn Vector và ID môi trường cho đúng máy.

```bash
export PORTAINER_VECTOR_BINARY=/opt/vector/bin/vector
export PORTAINER_LOG_EXPORT_LOKI_TARGETS='[{"EnvironmentID":1,"Name":"Review Loki","Endpoint":"http://127.0.0.1:3100","Tenant":"portainer-review","GrafanaURL":"http://127.0.0.1:3300","DatasourceUID":"pt-loki","DashboardUID":"portainer-logs"}]'
```

Mở [dashboard thử nghiệm](http://127.0.0.1:3300/d/portainer-logs/portainer-logs) từ trình duyệt trên máy đó. Nếu dùng máy Cloud, các URL loopback chỉ truy cập trực tiếp được ở đó hoặc qua chuyển tiếp cổng tương ứng. Dùng URL Grafana mà trình duyệt của người dùng thực sự truy cập được trong môi trường triển khai.

1. Global Admin mở **Stacks → tên stack → Log export** hoặc **Containers → Logs → Log export mappings**. Với container Compose, theo liên kết tới stack quản lý.
2. Trong **Live log search**, chọn toàn stack hoặc service rồi nhấn **Start sending to Loki**. Quy tắc cho service được ưu tiên hơn quy tắc toàn stack cho cùng đích. Container độc lập gắn với ID đầy đủ, cần tạo quy tắc mới khi thay container.
3. Theo dõi số luồng, số dòng đã chuyển cho Vector, số dòng bỏ qua và lần gửi gần nhất. Mở **Log mappings** và lọc **Loki** để tra cứu ngược. Chọn **Stop Loki export** để ngừng gửi. Xóa quy tắc đã dừng không xóa log trong Loki.
4. Chọn **Open in Grafana** để xem một giờ gần nhất. Ở Container Logs, URL kèm ID container. Ở Stack, URL kèm ID stack. Trong GitOps **Deployments**, chọn **View deployment logs** để xem khoảng từ 5 phút trước đến 15 phút sau lần triển khai. Đối chiếu theo thời gian có thể bao gồm log của nhiều phiên bản. Các lần chỉ preview hoặc không áp dụng thay đổi không có liên kết này.
5. Khi kết thúc thử nghiệm, dừng quy tắc Loki trước rồi chạy `docker compose -f deploy/standalone/observability/compose.review.yaml down`. Volume Loki được giữ lại.

## Lọc log trước khi gửi đến Loki

1. Global Admin chọn **Live log search → Search scope**. Chọn một service như `postgres` hoặc toàn stack. Với container độc lập, phạm vi là container đang xem.
2. **Automatic** giữ cách đọc hỗn hợp văn bản và JSON của quy tắc cũ. Chọn **JSON** hoặc **PostgreSQL jsonlog** để thêm điều kiện, hoặc chọn **Copy filter from** để sao chép kiểu đầu vào và bộ lọc của một quy tắc lưu trữ đã lưu cùng phạm vi hoặc toàn stack. Các thay đổi sau đó độc lập giữa hai quy tắc. Loki vẫn đọc cả stdout và stderr.
3. Dùng **Add condition** cho tối đa 8 điều kiện [Equals, Contains hoặc Regex](../LOG-MAPPINGS.md#lọc-theo-trường-json). Chọn **AND** hoặc **OR** cho cả nhóm. Để lọc app A trên PostgreSQL, chọn **AND** cho `app.user = app_a`, `app.application_name = app-a`, `app.dbname = review` và Regex `^(SELECT|UPDATE)$` trên `app.event_action`. Dùng role riêng cho mỗi app vì client có thể tự đặt tên ứng dụng.
4. Chọn **Start sending to Loki**. Portainer dùng Vector VRL để kiểm tra trước khi gửi. **Filtered** đếm các dòng không đủ điều kiện, **skipped** đếm các dòng bị bỏ do lỗi. Để sửa, dừng rồi bật lại với giá trị mới. Nếu có bộ lọc, các quy tắc Loki cho toàn stack và cho service không thể chạy chồng lên nhau. Việc dừng không xóa dữ liệu đã gửi.
5. **PostgreSQL jsonlog** yêu cầu từng dòng JSON trên Docker logs, thời gian UTC và thông điệp tiếng Anh. Đầu ra gồm `datetime`, `event_action`, `query_string`, `status`, `user`, `application_name` và `dbname` trong nội dung JSON. Chỉ các trường nguồn cố định được dùng làm nhãn Loki. Câu SQL có thể chứa dữ liệu nhạy cảm. Chỉ bật trên dữ liệu được phép gửi và kiểm tra quyền truy cập ở Grafana và Loki.

Bản Compose thử nghiệm có [dashboard App A](dashboard/pg-app-a.json) trong Grafana. Dashboard dùng datasource `pt-loki`, environment 1, stack 4, service `postgres` và stdout của bộ dữ liệu thử nghiệm. Nếu ID khác, đổi selector trong các panel. Các bộ đếm tính theo khoảng thời gian đang xem, bao gồm câu lệnh lỗi. **Open in Grafana** của Portainer vẫn mở dashboard chung theo stack. Bộ lọc của dashboard không giới hạn quyền truy cập datasource.

## Cấu hình cho môi trường sử dụng thật

Cấp sẵn Loki có xác thực và Grafana có phân quyền. Nhập [dashboard](dashboard/portainer-logs.json), trỏ tới đúng datasource Loki và giới hạn quyền theo tenant. Khi chạy Portainer bằng Compose, dùng `LOG_EXPORT_LOKI_TARGETS` trong [overlay](../compose.log-export.yaml). Với Docker, `127.0.0.1` bên trong container Portainer là chính container đó. Sử dụng endpoint HTTPS thực sự truy cập được từ Vector. Ví dụ sau dành cho danh sách phía server.

```json
[
  {
    "EnvironmentID": 7,
    "Name": "Payments production",
    "Endpoint": "https://loki.example.org",
    "Tenant": "payments-prod",
    "TokenFile": "/run/portainer-secrets/payments-loki",
    "GrafanaURL": "https://grafana.example.org",
    "DatasourceUID": "loki-payments-prod",
    "DashboardUID": "portainer-logs"
  }
]
```

- Mỗi environment có tối đa một đích tìm kiếm. Dùng tenant và datasource riêng. Cấu hình Grafana datasource gửi `X-Scope-OrgID` qua proxy tin cậy. Áp dụng xác thực, phân quyền, TLS và SSO ở gateway và Grafana. Bộ lọc dashboard không có tác dụng cách ly quyền. Chỉ Global Admin và Environment Admin có quyền trên environment mới nhận liên kết từ Portainer.
- Endpoint và GrafanaURL là URL gốc, không có query, fragment, userinfo hoặc dấu gạch chéo cuối. Chỉ cho phép HTTP trên loopback. Tệp token tùy chọn phải là file thường, đường dẫn tuyệt đối, chỉ tài khoản chạy Portainer đọc được, tối đa 8192 byte. Mount chỉ đọc vào Portainer khi cần. Không đưa token vào URL, UI, repo hoặc manifest của ứng dụng. Khi xoay token, dừng và bật lại quy tắc để Vector nạp giá trị mới.
- Thay đổi endpoint, tenant, tên đích hay đường dẫn token yêu cầu khởi động lại Portainer và phê duyệt lại quy tắc. Quy tắc cũ không được tự động gửi sang đích mới. Nếu người bật quy tắc mất quyền Global Admin, Portainer loại tuyến ở lần đối soát kế tiếp, thông thường sau 5 giây. Khi cấp lại quyền cần rà soát các quy tắc đang bật.
- Vector sử dụng sink Loki, nhãn `environment` và `stack` là ID, `service` là tên Compose và `stream` là stdout, stderr hoặc tty. Container độc lập dùng stack 0 và service `standalone`. Trường JSON gồm timestamp UTC, tên nguồn, ID container, thông điệp, mức log, request ID và trace ID nếu có. SHA chỉ được ghi khi revision trên container trùng bản triển khai. Trường ngoài danh sách cho phép bị bỏ qua. Bộ lọc chỉ che một số mẫu nhạy cảm, cần kiểm tra ứng dụng trước khi bật.
- Một luồng đọc Docker được chia cho các đích liên tục của cùng container. Giới hạn 32 tuyến đang đọc và bốn writer cho mỗi loại S3, Loki. Kênh Go chứa 32 sự kiện trên mỗi tuyến. Nếu đầy, sự kiện mới được tính là bỏ qua trên tuyến đó. Bộ đệm RAM Loki chứa 64 sự kiện và gom lô tối đa 1 MiB hoặc 1 giây. Giới hạn từng JSON sau mã hóa là 240 KiB. Không có cam kết giao nhận đúng một lần, khôi phục lịch sử hoặc xác nhận đã lập chỉ mục. Dung lượng và retention Loki do hạ tầng Loki quản lý.

## Dashboard và cảnh báo

Ví dụ LogQL cho service `api` của stack 42 trong environment 7.

```logql
{environment="7",stack="42",service="api"} | json | level="error"
```

Bản [quy tắc Loki Ruler](alerts/portainer-review/application.yaml) nhóm theo environment, stack và service. Cảnh báo cần tỷ lệ `error`, `fatal` hoặc `panic` trên 5% trong cửa sổ 5 phút, tối thiểu 20 dòng và điều kiện duy trì liên tục 5 phút. Theo dõi trạng thái qua API Ruler. Mẫu này không gửi thông báo. Cấu hình riêng Alertmanager và nơi nhận sau khi đã xác định người phụ trách.

```bash
curl -fsS -H 'X-Scope-OrgID: portainer-review' http://127.0.0.1:3100/prometheus/api/v1/rules
```

Bộ kiểm thử Go tích hợp chạy với `TEST_VECTOR_BINARY` trỏ tới phiên bản Vector 0.63.0 và `TEST_LOKI_REVIEW=1` khi đã khởi chạy bản Compose local. Kiểm thử ghi dữ liệu giả vào tenant review và truy vấn tenant khác để kiểm tra cách ly.
