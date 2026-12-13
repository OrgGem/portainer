# Một Vector cho mỗi Docker host kết nối qua Portainer Agent

Áp dụng cho **Docker Standalone trên Linux** với Portainer Agent thông thường. Một Docker daemon chạy một container `portainer-vector` cho tất cả các stack và container được duyệt. Các môi trường Docker Local qua Unix socket vẫn dùng [luồng local](LOG-MAPPINGS.md). Chưa hỗ trợ Edge Agent, Swarm, Kubernetes hoặc Docker TCP trực tiếp.

## Cài đặt lần đầu

1. Cài Portainer Agent trên host theo trình hướng dẫn **Environments → Add environment → Docker Standalone → Agent**. Cho phép Portainer Server kết nối đến Agent. Docker socket trên host cần nằm ở `/var/run/docker.sock`. Kiểm tra môi trường đã kết nối và có thể xem Containers.
2. Đăng nhập bằng tài khoản Global administrator. Trong **Log mappings → Collectors**, chọn **Agent environment** và đối chiếu **Docker host** với kết quả `docker info --format '{{.ID}}'` trên host.
3. Chọn **Install Vector → Confirm**. Portainer dùng kết nối Agent hiện tại để tải `timberio/vector:0.63.0-alpine` theo digest, tạo ba Docker volume và khởi động collector. Không cần mở thêm cổng hoặc cài Vector binary trên Portainer Server cho các host này.
4. Mở **Stacks → tên stack → Log export** hoặc **Containers → Logs → Log export mappings** trong đúng môi trường. Tạo đích Host và lưu quy tắc theo [hướng dẫn cấu hình](LOG-MAPPINGS.md). Bật **Start continuous export**. Global administrator cũng có thể liên kết đích S3 hoặc bật Loki nếu operator đã cấp đích cho environment.
5. Kiểm tra **Running**, thời điểm áp dụng và số cặp quy tắc–replica đã cấu hình trong **Collectors**. Đây là trạng thái tiến trình và cấu hình. Kiểm tra dữ liệu tại đích trước khi kết luận ghi thành công.

Chỉ cài trên host tin cậy. Docker socket được mount chỉ đọc nhưng quyền gọi Docker API qua socket vẫn tương đương quyền quản trị Docker. Vector có filesystem gốc và volume cấu hình chỉ đọc, bỏ toàn bộ Linux capabilities và không publish port. Cấu hình có thể chứa giá trị lọc. Giới hạn quyền đọc volume. Đừng đưa bí mật vào điều kiện lọc.

## Phân chia trách nhiệm

- Portainer Server lưu đăng ký theo environment, Docker daemon ID và container ID. Container mang nhãn `io.portainer.log-export.environment`. Nếu tên `portainer-vector` đang được dùng bởi container khác, Portainer từ chối quản lý container đó. Đăng ký cùng một host ở hai environment không tạo thêm collector.
- Server đối chiếu quyền người duyệt, stack, service và replica với Docker. Chỉ ID container đầy đủ đã xác minh mới vào danh sách nguồn. Trong lúc chờ quy tắc đầu tiên, Vector chỉ thu metric nội bộ rồi bỏ đi. Để loại một nguồn khỏi xuất log, đặt nhãn `io.portainer.log-export.exclude=true` rồi tạo lại container đó.
- Vector đọc log qua Docker socket ngay trên host. VRL lọc stream và trường JSON, phân tích PostgreSQL jsonlog và tạo JSONL, CSV hoặc TSV. File CSV/TSV liên tục không có tiêu đề. Các trường được đặt trong dấu ngoặc kép. Log ứng dụng đi trực tiếp từ host đến đích. Portainer Server không cần chuyển tiếp từng dòng log.
- Portainer đồng bộ khi bật hoặc tắt quy tắc và kiểm tra lại định kỳ 15 giây. Khi cấu hình thay đổi, server dừng collector, ghi volume cấu hình và chạy `vector validate --no-environment` trong container tạm không có mạng, socket hoặc volume log. Container tạm được gỡ sau kiểm tra. Collector khởi động lại sau khi cấu hình hợp lệ. Khi cấu hình mới không hợp lệ, collector bị dừng để tránh tiếp tục gửi theo quy tắc đã thu hồi.
- Collector dùng `restart: unless-stopped`. Nếu mất kết nối đến server hoặc Agent, Vector tiếp tục dùng cấu hình gần nhất. Thay đổi quy tắc, thay thế replica hoặc thu hồi quyền chỉ có hiệu lực sau khi kết nối lại và đồng bộ thành công. Nếu cần ngừng khẩn cấp trong khi mất kết nối, quản trị viên host có thể dừng `portainer-vector` trên host. Khi kết nối trở lại, dùng **Stop Vector** trong Portainer để lưu trạng thái dừng.
- Mỗi host hỗ trợ tối đa 32 cặp quy tắc–replica. Vượt ngưỡng sẽ dừng đồng bộ và dừng collector. Giảm số nguồn hoặc quy tắc rồi đồng bộ lại. Log phát sinh trong thời gian restart có thể bị bỏ lỡ. Chưa hỗ trợ phát lại bằng **Export now** cho Agent.

## Đích xuất

| Đích | Cấu hình và giới hạn |
| --- | --- |
| Host | Xem tên Docker volume tại **Collectors → Host exports**. Trong container, file nằm dưới `/exports/env-<id>/host-<destination>/.../rule-<id>/v<version>/YYYY/MM/DD/HH.<codec>` theo UTC. Quota và retention của Portainer Server chỉ áp dụng cho Docker Local. Theo dõi dung lượng và đặt chính sách lưu trữ riêng trên host. |
| S3 | Dùng [catalog S3](LOG-S3.md) với `EnvironmentID` của Agent. Vector nhận quyền từ IAM role khả dụng trên host. Server không chuyển AWS key. Kiểm tra quyền ghi, Lifecycle và kết nối từ host. Không dùng thao tác kiểm tra IAM của server để xác nhận role của host. |
| Loki | Dùng [catalog Loki](observability/README.md) với `EnvironmentID` của Agent, endpoint HTTPS truy cập được từ host, tenant và datasource riêng. Chỉ hiện đích không yêu cầu `TokenFile`. File token trên server không được chuyển qua Agent. Giới hạn quyền truy cập dịch vụ thu log ở mạng và gateway. |

S3 và Loki hiện dùng hàng đợi trong bộ nhớ. Restart hoặc sự cố có thể làm mất dữ liệu chưa gửi. Volume `-data` dành cho dữ liệu nội bộ của Vector.

## Kiểm tra và gỡ cài đặt

Trên host, xem trạng thái, đường dẫn các file và lỗi của collector bằng các lệnh sau.

```sh
docker inspect portainer-vector --format '{{.State.Status}} {{.HostConfig.RestartPolicy.Name}}'
docker exec portainer-vector find /exports -type f
docker logs --tail 50 portainer-vector
```

**Sync and restart** buộc áp dụng lại cấu hình. **Stop Vector** tạm ngừng toàn bộ luồng trên host. **Start Vector** tiếp tục các quy tắc đã bật. Khi gỡ môi trường, hãy tắt các quy tắc, chọn **Stop Vector → Remove collector**, rồi mới ngắt Agent. Docker volume vẫn còn sau khi gỡ. Cài mới tạo các volume mới. Nếu container bị xóa ngoài Portainer và đăng ký cũ vẫn còn, **Install Vector** trên cùng host sẽ dùng lại tên volume cũ.

## Kiểm thử trong repo

Chạy với Vector 0.63.0 để kiểm tra cả cấu hình và thực thi VRL.

```sh
TEST_VECTOR_BINARY=/path/to/vector go test -count=1 ./api/stacks/logexport ./api/http/handler/stacks -run Collector
pnpm exec vitest run app/react/portainer/log-mappings/CollectorPanel.test.tsx
```
