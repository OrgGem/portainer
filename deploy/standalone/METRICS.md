# Monitoring cho Docker Standalone

Áp dụng cho bản tùy chỉnh Portainer CE 2.45.6 và Docker Standalone Linux.

## Theo dõi môi trường

- Mở **Global Monitoring** ở sidebar để lọc theo tên, nhóm và trạng thái kết nối. Chỉ đo các host online trên trang hiện tại, tối đa 10 môi trường mỗi trang. Trình duyệt chạy tối đa ba request metrics cùng lúc. Nhấn tên host để xem chi tiết.
- Trong môi trường, mở **Monitoring** hoặc **Dashboard → Host health → View monitoring**. Dashboard chỉ lấy số đo host. Trang chi tiết lấy thêm một batch thống kê workload, ngoại trừ khi xem Storage.
- **Overview** hiển thị CPU, RAM, filesystem chứa dữ liệu Docker, container unhealthy hoặc restarting và tối đa 60 mẫu trong thời gian mở trang. Biểu đồ dùng thời điểm lấy mẫu, ngắt đường khi thiếu dữ liệu. Mức dùng từ 90% trên cùng mount trong hai mẫu liên tiếp kích hoạt cảnh báo. Không lưu lịch sử xuống database.
- **Top services** và **Containers** hiển thị 5 hoặc 10 mục theo CPU, RAM, tốc độ nhận/gửi mạng hoặc đọc/ghi block. Service được nhóm theo project Compose và tên service trong môi trường. Mở một service để xem các replica và link tới log. Container độc lập được xếp riêng.
- **Storage** liệt kê filesystem và phần trống. Các bind mount cùng device chỉ hiển thị một lần, ưu tiên mount chứa Docker. Global Admin xem được trạng thái cấu hình Managed Vector và lịch [đồng bộ file ngày](LOG-DAILY.md) đã chọn. Nút **Check archive quota** dành cho HostWorker. Quota archive và dung lượng filesystem là hai số đo riêng.
- **Refresh** hỗ trợ 30, 60, 120, 300 giây hoặc **Off**. Sau lần đầu, đồng hồ của từng nguồn bắt đầu khi request hoàn tất. Ví dụ, request bắt đầu lúc 10:00:00 và nhận xong lúc 10:00:08 sẽ chạy tiếp sớm nhất lúc 10:00:38. Đổi tab, focus và reconnect không bỏ qua giới hạn. Khi lỗi, khoảng chờ tăng tối đa 5 phút. Nếu tắt tự động, dùng **Refresh now** trên trang chi tiết sau thời gian chờ.
- **Offline** phản ánh trạng thái môi trường, **Partial** cho biết thiếu số đo, **Stale** cho biết mẫu cũ hơn hai chu kỳ. **Access denied** yêu cầu kiểm tra quyền. Nếu Docker trả về CgroupDriver bằng none, CPU và RAM của container đang chạy sẽ không được xếp hạng vì Docker có thể trả số liệu của nhóm cha.


## Giao diện

- **Containers**: cột **CPU / RAM / Storage**, mỗi hàng có số đang dùng / giới
  hạn, thanh tỷ lệ và sparkline. CPU tính theo core (0,50 core = nửa CPU).
- **Home** và **Environments**: CPU/RAM host, filesystem đầu tiên và danh sách
  **More host filesystems** để xem từng mount. Phần này nằm ngoài link mở
  environment nên mở danh sách mount không làm chuyển trang.
- Hiện mount đầu tiên ngay trên hàng; mở **More volume / bind mounts** để xem
  các mount còn lại, tên volume, đường dẫn trong container và trạng thái read-only.
- CPU/RAM lấy lại sau ít nhất 30 giây khi hàng nằm gần vùng nhìn thấy. Dừng polling
  khi tab trình duyệt ẩn. Sparkline giữ tối đa 30 mẫu trong component hiện tại,
  không phải cơ sở dữ liệu lịch sử giám sát. Khi chưa biết quota, sparkline dùng
  thang đo theo các mẫu dung lượng gần nhất; không vẽ thanh phần trăm. Dung lượng Docker cache tối đa 60 giây;
  thời gian mẫu storage nằm trong tooltip dưới metrics.
- Lỗi hoặc không có số liệu hiển thị **Unavailable**. Không biến dữ liệu thiếu
  thành 0; container dừng mới hiển thị CPU/RAM bằng 0.

## Ý nghĩa của số đo

| Số đo | Đang dùng | Tổng/giới hạn |
| --- | --- | --- |
| Container CPU | Delta Docker CPU stats, đơn vị core | Nhỏ nhất giữa host CPU, NanoCPUs/CpuQuota và cpuset nếu có |
| Container RAM | Docker memory usage trừ inactive file cache khi có | Hard memory limit, tối đa bằng RAM host; không dùng memory reservation làm hard limit |
| Writable layer | Docker `SizeRw`; không cộng image layers | `StorageOpt.size` khi Docker khai báo; nếu thiếu: no known quota |
| Volume data | Docker system df volume `UsageData.Size` khi có | Không giả định volume có quota; thiếu quota hiển thị rõ |
| Shared filesystem | Blocks đã dùng của filesystem chứa mount source | Tổng filesystem dùng chung, **không phải quota riêng của volume** |
| Host RAM | `MemTotal - MemAvailable` | RAM Linux host/VM |
| Host CPU | Delta `/proc/stat`, trừ idle và iowait | CPU host/VM |

Bind mount không có phép đo dung lượng thư mục qua Docker; UI vẫn có thể hiển
thị filesystem chứa nó. Không quét `du` đệ quy trên dữ liệu ứng dụng. Các mount
có thể cùng một filesystem nên **không cộng các tổng mount với nhau**. Disk I/O
không được dùng làm dung lượng ổ. Filesystem host loại pseudo mounts, overlay
của từng container, mount runtime Docker/containerd; giữ tối đa 128 mount.

## Cấu hình nguồn host

`compose.yaml` đã thêm mount chỉ đọc `/:/host` và:

```yaml
environment:
  PORTAINER_METRICS_HOST_ROOT: /host
  PORTAINER_METRICS_ENDPOINT_URL: unix:///var/run/docker.sock
```

Bộ đọc host chỉ chạy khi **Type = Docker** và URL environment trùng đúng URL
đã cấu hình. Các đường dẫn mount nguồn chỉ được đọc trong `/host` bằng Go
`os.OpenRoot`, không được thoát qua `..` hoặc symlink. Portainer đã có Docker
socket; mount host phục vụ đọc `/proc` và filesystem capacity, không cần
`privileged` hay mount socket mới.

Trên Docker Desktop, CPU/RAM là số đo **Linux VM của Docker**, không phải tổng
CPU/RAM Windows. Ổ Windows chỉ xuất hiện nếu đã được mount vào Linux VM;
không kiểm kê trực tiếp Windows. Filesystem chứa dữ liệu Docker được đưa lên đầu.
Mount mới tạo sau khi khởi động Portainer có thể
cần recreate Portainer để xuất hiện trong mount namespace (Compose dùng bind
propagation mặc định). Không tự thay đổi quota hay mount của container ứng dụng.

Nếu không muốn cấp host root: bỏ mount `/host` và biến `PORTAINER_METRICS_HOST_ROOT`.
Container CPU/RAM, writable layer và kích thước named volume vẫn hoạt động;
host CPU/RAM chỉ có capacity từ Docker, usage và từng filesystem sẽ unavailable.

## Bật số đo trên Agent

Dùng image Agent tùy chỉnh cùng bản phát hành với Server. Để tự build, chạy lệnh sau tại thư mục gốc repo.

```sh
docker build -f deploy/standalone/agent/Dockerfile -t portainer-monitoring-agent:local .
```

Trên mỗi máy Linux muốn đo, giữ các thiết lập Agent hiện có và thêm mount cùng biến sau vào service Agent. Thay image rồi tạo lại Agent theo quy trình triển khai của host. Chỉ cấp mount này cho image tin cậy vì nó cho phép đọc filesystem host.

```yaml
services:
  agent:
    image: portainer-monitoring-agent:local
    environment:
      PORTAINER_METRICS_HOST_ROOT: /host
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /var/lib/docker/volumes:/var/lib/docker/volumes
      - /:/host:ro
```

Server gọi `GET /host/metrics` qua kết nối Agent đã xác thực, dùng cùng cơ chế chữ ký và target như các API host khác. Không cần cổng mới. Phiên bản 1 trả số đo từ chính máy chạy Agent. Xác nhận nguồn **Linux host · Portainer Agent** và so sánh tổng CPU với Docker info trên host đó.

Agent cũ hoặc chưa bật mount vẫn cung cấp capacity Docker và có thể trả thông tin filesystem qua `/host/docker-storage`. Nguồn này tính cả reserved blocks vào phần đã sử dụng. Server không dùng CPU/RAM máy Local để thay thế số đo trên Agent. Để tắt, bỏ biến và mount rồi tạo lại Agent. Số liệu container dùng Docker proxy và header `X-PortainerAgent-Target` như trước.

Tham khảo mã nguồn Agent:
[host info](https://github.com/portainer/agent/blob/2.45.3/http/handler/host/host_info.go),
[Docker storage](https://github.com/portainer/agent/blob/2.45.3/http/handler/host/host_docker_storage.go).

## API và phân quyền

```text
GET /api/endpoints/{id}/metrics
GET /api/endpoints/{id}/containers/{containerId}/metrics
GET /api/endpoints/{id}/monitoring/metrics?view=workloads
```

API kiểm tra quyền environment ở mỗi request. Container luôn đi qua inspect
proxy mới để kiểm tra quyền tài nguyên/stack/team trước khi dùng cache; không
cache quyết định cho phép. Chỉ trả DTO metrics đã chọn trường, không trả Docker
Env, Compose, command, label hay secret. Cache chia theo environment, URL,
user và Agent target, tối đa 256 entries/32 MiB. Fetch metrics giới hạn 6 request
đồng thời, response tối đa 8 MiB, request timeout 15–20 giây.

Endpoint workload cần đủ `environment.view`, `metrics.view` và `containers.view` với vai trò tùy chỉnh. Mỗi request lấy lại danh sách qua Docker proxy đã lọc theo quyền. Batch chỉ lấy tối đa 30 container đang chạy, ba luồng đọc cho mỗi lượt trong ngân sách 12 giây. Các lần tiếp theo luân phiên danh sách, tối đa sáu lượt đọc Docker đồng thời trên Server. Không gọi system df cho bảng Top. Cache batch tách theo user, môi trường và target, tối đa 128 phạm vi. Chỉ đưa container còn quyền vào kết quả.

**Measured** thể hiện số container có đủ số liệu cho tiêu chí đang chọn. Chỉ xếp hạng service khi đã đo đủ các replica đang chạy. Tốc độ tính bằng byte mỗi giây giữa hai lần đọc cùng container, cùng thời điểm khởi động và cùng tập thiết bị. Khi bộ đếm giảm, thiếu dữ liệu hoặc vừa restart thì chờ mẫu kế tiếp.

## Kiểm thử Docker thật

```powershell
$env:PORTAINER_TEST_IMAGE = 'portainer-monitoring:local'
python deploy/standalone/tests/metrics_smoke.py
$env:PORTAINER_TEST_AGENT_IMAGE = 'portainer-monitoring-agent:local'
$env:TEST_AGENT_METRICS = 'mounted'
python deploy/standalone/tests/agent_ping_smoke.py
$env:TEST_AGENT_METRICS = 'disabled'
python deploy/standalone/tests/agent_ping_smoke.py
```

Script dùng container/volume tên ngẫu nhiên rồi xóa đúng các resource đó.

## Thời điểm đo RAM và disk trên Docker host

`sampledAt` của mẫu host Linux dùng thời điểm ngay trước khi đọc RAM. `storageSampledAt` ghi thời điểm hoàn tất quét filesystem. Khi trả kết quả từ cache, Agent giữ nguyên hai thời điểm này. `servedAt` là lúc trả phản hồi. Server tính tuổi mẫu từ thời gian trên cùng đồng hồ Agent và tính cả độ trễ yêu cầu khi kiểm tra ngân sách.

Với Agent cũ thiếu thời gian disk riêng hoặc có hai thời điểm trùng nhau, bộ điều khiển cộng thêm 10 giây vào tuổi mẫu khi xét cấp phát. Đây là thời gian tối đa của một lượt đo host. Nếu thiếu cả thời gian trả phản hồi và HTTP Date hợp lệ, bộ điều khiển chờ mẫu có thể xác minh. Cập nhật cả Server và Agent để hai bên cùng dùng thời điểm đo RAM mới.
