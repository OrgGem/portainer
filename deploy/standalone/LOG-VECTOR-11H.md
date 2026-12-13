# 11H · Lưu log khi Portainer hoặc Agent mất kết nối

Bản thử nghiệm cho Docker Standalone Linux. Vector tiếp tục xử lý cấu hình đã áp dụng khi Server hoặc Agent ngừng chạy. Nếu bật `HostWorker`, một worker tại host nhận log qua loopback, ghi file, kiểm tra quota và quét retention độc lập với Portainer. S3 và Loki vẫn nhận dữ liệu trực tiếp từ Vector.

Xem [dashboard 11I và cách cho phép quản trị viên chỉnh số ngày lưu](LOG-VECTOR-11I.md). Các giá trị đã lưu trong UI được ưu tiên cho từng UUID còn được host cho phép.

## 1. Chọn host trước khi cài collector

Áp dụng cho **đăng ký mới** trên Local hoặc Agent. Giữ nguyên collector đang chạy, kể cả Local đã chuyển từ thư mục cũ. Không gỡ một collector đang có dữ liệu chờ để thử tính năng này. Xem [điều kiện cài Vector](LOG-AGENT.md).

Lấy ID của Docker daemon bằng `docker info --format '{{.ID}}'` tại host. Đối chiếu với **Log mappings → Collectors** và ID environment. Trên Portainer Server, thay các ID trong ví dụ sau rồi cấu hình biến môi trường và khởi động lại Server.

```sh
export PORTAINER_VECTOR_HOT_RELOAD=2
export PORTAINER_VECTOR_STORAGE='[{"EnvironmentID":2,"HostID":"DOCKER_DAEMON_ID","HostWorker":true,"Host":{"DiskMiB":300,"WhenFull":"block"},"S3":{"DiskMiB":300,"WhenFull":"block"},"Loki":{"DiskMiB":300,"WhenFull":"block"}}]'
```

Một phần tử cho mỗi cặp environment và daemon, tối đa 128. Nếu chỉ một trong hai ID khớp, Portainer từ chối cài. Trước khi chọn **Install Vector**, kiểm tra cấu hình hiển thị. Portainer lưu lựa chọn khi đăng ký. Thay biến trên server không thay đổi hàng đợi hoặc cách ghi của collector đã đăng ký.

- Bỏ một loại đích để giữ mặc định. Chọn `DiskMiB` từ 300 đến 4096 cho đĩa hoặc 0 cho RAM với 64 sự kiện. Khi bật `HostWorker`, Host phải dùng đĩa. Có thể chỉ cấu hình S3 hoặc Loki và bỏ `HostWorker` để bỏ qua bước 2.
- `block` tạo áp lực ngược khi đầy và có thể làm chậm các đích khác cùng nguồn. Chỉ dùng `drop_newest` khi được phép mất log mới. Theo dõi `buffer_discarded_events_total` khi thu thập metrics của Vector.
- Mỗi lần kích hoạt rule có một hàng đợi riêng, dùng chung giữa các replica. Giới hạn hiện tại là 32 tuyến. Ví dụ 10 rule dùng 300 MiB mỗi rule cần dự trù ít nhất 3.000 MiB cộng chi phí filesystem, hàng đợi cũ và file xuất. Dành dung lượng riêng cho volume `-data` và giám sát đĩa Docker.
- Dừng hoặc đổi rule có thể để lại dữ liệu chưa gửi trên volume `-data`. Lần bật sau dùng hàng đợi mới. Chưa có tự động xóa hay phát lại hàng đợi cũ. Khi đang nghẽn, hãy khôi phục đích và đối soát trước khi đổi rule.

## 2. Cài worker trên chính Docker host

Đăng ký đích Host và lấy UUID từ cấu hình log của environment. Tạo `storage.json` theo ví dụ sau. Thay ID và UUID trước khi dùng. File này chỉ chứa chính sách lưu trữ.

```json
{
  "EnvironmentID": 2,
  "QuotaMiB": 1024,
  "Destinations": {
    "12345678-1234-4321-8432-000000000000": 7
  }
}
```

Từ thư mục gốc repo, build binary Linux phù hợp CPU host. Chép binary, cấu hình, script và unit tới host nếu build ở máy khác. Chạy lệnh cài đặt bằng tài khoản quản trị host có quyền Docker. Kiểm tra ID đầy đủ của container với Portainer.

```sh
CGO_ENABLED=0 go build -trimpath -mod=readonly -ldflags='-s -w' -o ./logstore ./api/cmd/logstore
install -d -m 0755 /etc/portainer-logstore
install -m 0755 ./logstore /etc/portainer-logstore/logstore
install -m 0644 ./storage.json /etc/portainer-logstore/storage.json
install -m 0755 deploy/standalone/logstore/run.sh /usr/local/sbin/portainer-logstore
install -m 0644 deploy/standalone/logstore/portainer-logstore@.service /etc/systemd/system/
id=$(docker inspect -f '{{.Id}}' portainer-vector)
portainer-logstore "$id" init
systemctl daemon-reload
systemctl enable --now "portainer-logstore@$id.service"
```

Chỉ chạy `init` một lần trên volume trống. Script kiểm tra image đã ghim, nhãn của worker và volume chỉ đọc của Vector. Worker chạy với UID/GID 65532, có quyền ghi riêng trên volume 0700, không nhận Docker socket hoặc tài khoản Portainer. Worker dùng chung namespace mạng và PID với Vector. Không chia sẻ hai namespace này với ứng dụng khác. Không công khai cổng 18686.

Có thể chạy trực tiếp `portainer-logstore "$id"` ở foreground để thử. Script đợi 5 giây giữa các lần kiểm tra khi Vector dừng. Khi container khởi động lại, worker tham gia namespace mới. Nếu thay container, dừng service gắn với ID cũ, xác minh đăng ký và volume rồi cấu hình lại bằng ID mới.

## 3. Xác nhận ghi và retention

```sh
docker exec "portainer-logstore-${id:0:12}" wget -Y off -qO- http://127.0.0.1:18686/status
```

1. Kiểm tra `EnvironmentID`, `LimitBytes`, `RemainingBytes` và `DeleteExpired=false`. Bật một rule Host thử nghiệm. Xác minh `Written` tăng và đối chiếu file dưới `/exports/env-<id>/host-<uuid>/` trong worker. `Synced` xác nhận Vector đã áp dụng cấu hình. Cần đối soát dữ liệu tại từng đích để xác nhận giao nhận.
2. Worker quét khi khởi động và mỗi 15 phút. Mỗi UUID nhận số ngày giữ file liên tục từ 0 đến 3650. Giá trị 0 giữ vô hạn. Cả giờ UTC của phân vùng và thời điểm sửa file phải quá hạn. Xem `Retention` theo UUID, số file, byte và lỗi trước khi cho phép xóa. Chính sách file xuất thủ công, S3 Lifecycle và retention của Loki được quản lý riêng.
3. Mặc định worker chỉ thống kê. Khi đã duyệt việc xóa, dùng `systemctl edit "portainer-logstore@$id.service"` và đặt nội dung bên dưới. Khởi động lại service để áp dụng, kể cả sau khi thay `storage.json`. **Lần quét đầu tiên có thể xóa ngay file quá hạn.**

```ini
[Service]
ExecStart=
ExecStart=/usr/local/sbin/portainer-logstore %i -apply-retention
```

Để dừng xóa, bỏ tham số trên và restart service rồi kiểm tra lại `DeleteExpired`. Khi ngừng sử dụng, đối soát log, dừng rule, xác nhận đã dừng, chạy `systemctl disable --now "portainer-logstore@$id.service"` trước khi gỡ collector. Giữ volume cho tới khi hoàn tất đối soát.

## Khi xảy ra sự cố

- Quota tính theo byte file trên toàn bộ volume xuất, gồm ký tự xuống dòng. Worker trả HTTP 503 khi hết quota, thiếu dung lượng trống, ghi lỗi hoặc UUID hợp lệ chưa được đăng ký. Kiểm tra `Deferred` và dung lượng, sửa chính sách rồi restart worker. Bộ đếm được đặt lại mỗi lần worker khởi động.
- Mỗi yêu cầu chứa một sự kiện tối đa 4 MiB. Worker đồng bộ file trước khi trả thành công. Quét retention và ghi file dùng chung khóa. Cần đo tải thực tế vì quét lâu có thể gây timeout và gửi trùng. Sự cố trước khi Vector đồng bộ đĩa hoặc Docker xoay log khi nguồn bị nghẽn có thể làm mất dữ liệu.
- Khi dừng chính Vector, worker cùng dừng. Trong thời gian đó host không chạy retention. Mất kết nối tới Portainer hoặc Agent vẫn cho phép cả hai tiến trình hoạt động.

## Kiểm thử lại trên Docker daemon thử nghiệm

Xem [điều kiện cho bộ thử hai daemon](LOG-AGENT.md). Kịch bản S3 dùng bộ nhận PUT cục bộ có phản hồi 503. Kiểm thử vòng đời dùng container chạy sleep để kiểm soát thời điểm thay namespace.

```sh
TEST_VECTOR_BINARY=/path/to/vector go test -count=1 -v ./api/stacks/logexport -run Storage
bash deploy/standalone/tests/logstore_lifecycle.sh
TEST_VECTOR_STORAGE=1 bash deploy/standalone/tests/vector_acceptance.sh
```
