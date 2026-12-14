# 11I · Theo dõi giao nhận và chỉnh retention trên host

## Xem số liệu

Đăng nhập bằng tài khoản quản trị toàn cục. Vào **Log mappings → Collectors**, chọn environment Local hoặc Agent. Khi collector đang chạy, cấu hình đã `Synced` và không có yêu cầu dừng chờ xác nhận, chọn **View delivery and retention**. Nếu collector dùng cấu hình trước 11I, thực hiện **Sync configuration** một lần và chờ xác nhận. Với collector chưa bật hot reload, thao tác này có thể khởi động lại Vector. Xem [cách bật hot reload](LOG-AGENT.md).

Khi mở bảng, Portainer lấy mẫu mỗi 30 giây. **Refresh metrics** lấy mẫu ngay. Đóng bảng để ngừng truy vấn. Mỗi dòng ứng với một lần bật rule đang chạy, gộp các replica của rule. Khi thay đổi rule hoặc đổi tenant, các chuỗi số liệu có ID lần bật cũ không được gán cho lần mới.

| Chỉ số                               | Cách đọc                                                                                                                      |
| ------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------- |
| Sent                                 | Số sự kiện Vector báo đã gửi qua đích của rule. Đối soát file, object hoặc truy vấn Loki để xác nhận dữ liệu thực nhận.       |
| Buffered                             | Số sự kiện chờ và dung lượng hàng đợi khi Vector có thông tin. Cảnh báo từ 80% mức tối đa. Hàng đợi đĩa dùng volume riêng.    |
| Dropped on overflow                  | Số sự kiện buffer loại bỏ khi đầy. Kiểm tra `drop_newest`, tốc độ nhận tại đích và dung lượng.                                |
| Sink discards, Errors, HTTP failures | Bộ đếm riêng của Vector. Một sự kiện có thể gặp lỗi nhiều lần rồi gửi thành công. Tránh cộng các cột để suy ra số log mất.    |
| Host storage                         | Dung lượng theo quota của volume xuất. Cảnh báo khi còn tối đa 10%. Theo dõi thêm dung lượng vật lý của Docker host.          |
| Events written, Deferred attempts    | Số lần worker ghi thành công và số lần hoãn ghi. Kiểm tra quota, dung lượng đĩa, quyền ghi và UUID đích khi số lần hoãn tăng. |

Bộ đếm có thể đặt lại khi tiến trình khởi động lại. Cảnh báo hiển thị trong bảng và có thể phản ánh lỗi trong quá khứ. Khi mất kết nối, bảng ngừng hiển thị mẫu cũ như dữ liệu hiện tại. `Waiting for metrics` nghĩa là chưa quan sát được bộ đếm tương ứng. `Synced` tiếp tục chỉ xác nhận cấu hình Vector.

## Đặt số ngày giữ log theo đích Host

Áp dụng cho collector đã đăng ký `HostWorker` theo [hướng dẫn 11H](LOG-VECTOR-11H.md). Cập nhật cả binary worker và script trên host. Chỉ cấp quyền sửa cho môi trường mà quản trị viên Portainer được phép quyết định thời gian lưu log. Giữ riêng namespace mạng của Vector và worker vì API nội bộ tin cậy các tiến trình trong cùng namespace.

1. Dùng `systemctl edit "portainer-logstore@$id.service"`. Đặt lệnh bên dưới để cho phép chỉnh ngày với chế độ xem trước. Nếu host đã có `-apply-retention`, bỏ cờ này sẽ tạm ngưng xóa. Giữ cờ đó chỉ khi chính sách xóa đã được phê duyệt.

```ini
[Service]
ExecStart=
ExecStart=/usr/local/sbin/portainer-logstore %i -manage-retention
```

2. Khởi động lại worker bằng `systemctl restart "portainer-logstore@$id.service"`. Kiểm tra trên bảng rằng worker báo đúng quota, đích và trạng thái xóa. Cấu hình mặc định chỉ cho xem. Đích phải có trong cả danh sách Host của Portainer và `storage.json` trên host để có thể sửa.
3. Nhập 0 để giữ vô hạn hoặc 1–3650 ngày. Chọn **Preview retention**. Worker quét file xuất liên tục và trả số file cùng dung lượng quá hạn. Quá trình xem trước không xóa file.
4. Kiểm tra lại số ngày, đánh dấu xác nhận và chọn **Save retention**. Mã xem trước có hiệu lực 5 phút và chỉ dùng được một lần. Đổi giá trị, tạo bản xem trước khác cho cùng đích hoặc khởi động lại worker sẽ yêu cầu xem trước lại.
5. Chỉ coi thay đổi đã lưu khi worker xác nhận. Nếu mất kết nối giữa lúc lưu, dùng **Refresh metrics** và đối chiếu chính sách trước khi thử lại. Lượt quét định kỳ tiếp theo áp dụng chính sách mới nếu host bật `-apply-retention`. Khởi động lại worker có thể kích hoạt quét ngay lập tức. Các file đủ điều kiện có thể thay đổi sau thời điểm xem trước.

Worker lưu số ngày đã chỉnh vào `/exports/.portainer-retention.json` bằng cách ghi file tạm, đồng bộ và đổi tên. Dung lượng file này được tính vào quota. Worker nạp các giá trị đã lưu cho UUID còn được host cho phép trước lượt quét đầu tiên, kể cả khi tắt quyền chỉnh sửa. Để trở về giá trị của `storage.json`, đặt lại số ngày trong UI rồi tắt quyền chỉnh sửa. Nếu file chính sách bị hỏng hoặc sai environment, worker từ chối khởi động. Kiểm tra bản sao lưu trước khi khôi phục.

UI không thể thay đổi quota, thêm UUID vào danh sách cho phép trên host hoặc bật quyền xóa. Retention cho S3, Loki, file xuất thủ công và hàng đợi của các lần kích hoạt cũ vẫn được quản lý riêng.

## Vận hành và kiểm thử

Vector cung cấp một tập chỉ số nội bộ đã lọc qua `127.0.0.1:18687/metrics`. Worker dùng `127.0.0.1:18686`. Không công khai các cổng này. Mỗi lần lấy mẫu hoặc thao tác retention dùng một container trợ giúp ngắn hạn trên đúng Docker daemon. Container dùng image đã ghim, quyền người dùng thường, filesystem chỉ đọc, không được cấp Docker socket hay volume log. Portainer xác minh host, container đăng ký và lần khởi động. Dashboard không gửi log ứng dụng về server.

- `GET /api/stacks/log-mappings/collector/delivery` trả bộ đếm theo rule và tình trạng worker.
- `POST /api/stacks/log-mappings/collector/retention` xem trước hoặc xác nhận số ngày. Cả hai đường dẫn yêu cầu `environmentId`, `containerId` và quản trị viên có quyền truy cập environment.
- Chạy lại trên máy thử theo [điều kiện của lab hai daemon](LOG-AGENT.md). Bộ thử đầu xác minh worker giữ nguyên chính sách khi thay tiến trình. Bộ thử sau gồm Local, Agent, PostgreSQL, S3 mô phỏng, Loki và Grafana.

```sh
bash deploy/standalone/tests/logstore_lifecycle.sh
TEST_VECTOR_STORAGE=1 bash deploy/standalone/tests/vector_acceptance.sh
```

## Khi lưu retention bị gián đoạn

Worker bật quản lý retention dành riêng 8 KiB trong quota để thay file chính sách. Nếu không xác nhận được bước ghi bền vững, worker khóa thao tác sửa và xóa theo hạn. Thư mục đánh dấu `.portainer-retention.json.pending` còn tồn tại sẽ chặn khởi động lại.

Dừng worker, sao lưu volume và đối chiếu `.portainer-retention.json` với chính sách đã duyệt gần nhất. Nếu cần, phục hồi bản đã xác nhận. Kiểm tra dung lượng và tình trạng filesystem. Chỉ sau khi xác minh xong, dùng `rmdir` cho đúng thư mục đánh dấu rỗng. Khởi động thử khi tắt `-apply-retention`, xem trước danh sách file hết hạn và xác nhận lại trước khi bật xóa. Nếu chưa rõ chính sách nào hợp lệ, giữ worker dừng và bảo toàn dữ liệu.
