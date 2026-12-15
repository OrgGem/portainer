# Kế hoạch triển khai Monitoring và xuất log theo ngày

**Đề xuất để duyệt** · Đối chiếu bản `v2.45.5-custom.2`, commit `c3c271fe0` trên `codex/standalone-stack-controls`. Tên màn hình, API mới và các giá trị mặc định dưới đây là thiết kế dự kiến. Chưa thay đổi ứng dụng, dữ liệu hoặc collector.

## Quyết định đề xuất

1. Thêm **Global Monitoring** và **Environment Monitoring** ngay trong Portainer. Dùng lại metrics hiện có. Chỉ lấy bảng xếp hạng khi người dùng xem chi tiết một môi trường. Khoảng nghỉ tối thiểu 30 giây sau khi nhận xong lượt trước.
2. Cho Global Admin chọn nguồn mount duy nhất của `/exports` khi cài Managed Vector. Mặc định giữ Docker volume hiện tại. Nếu đã cài, đổi mount cần thay container có kiểm soát.
3. Giữ file giờ làm dữ liệu gốc. Một tiến trình nhỏ chạy trên cùng Docker host, đọc kho gốc ở chế độ chỉ đọc và tạo file ngày trong thư mục khác. Có thể triển khai tính năng này độc lập cho collector đang dùng volume mà không di chuyển log hoặc khởi động lại Vector.

**Ưu tiên** — Nếu chỉ cần một file ngày trên host, làm phần đồng bộ trước khi thay mount cho collector đang chạy. Nếu cần xem cả cây log giờ từ host, bật thêm bind mount. Mỗi lựa chọn giải quyết một mục đích riêng.

## 1. Phạm vi và thực trạng

| Khu vực | Đã có trong repo | Phần bổ sung |
| --- | --- | --- |
| Docker Local và Agent | Home, Environments, Containers có CPU / RAM / Storage. `ResourceUsagePanel` đang đặt 10 giây khi hàng hiển thị. Dashboard chủ yếu là tổng quan và Traffic. | Hai màn hình monitor, quy tắc 30 giây, thông tin độ mới và mức bao phủ mẫu. |
| Đo host | Local Linux đọc `/proc` và filesystem qua mount chỉ đọc khi URL khớp. Với Agent, Server lấy capacity Docker và thử `/host/docker-storage`. | Đo host trực tiếp tại Agent và duy trì tương thích với phiên bản cũ. |
| Managed Vector | `/exports` thường là volume của collector. `LocalExportRoot` phục vụ chuyển đổi Local cũ. Các mount thêm bị cấm chồng lên `/exports`. | Cấu hình riêng cho vị trí lưu archive và kiểm tra đúng daemon khi cài, thay, khôi phục. |
| Host logs | Vector hoặc HostWorker ghi theo giờ UTC, phân vùng theo environment, destination, nguồn, rule, phiên bản. Retention và replay nhận dạng cấu trúc này. | Tạo bản theo ngày từ dữ liệu đã ghi, có trạng thái, đối soát và retention riêng. |

Phạm vi đầu tiên là Docker Standalone Linux, Local Unix socket và Agent tiêu chuẩn. Không bắt buộc Prometheus, Grafana, cài thêm Vector thứ hai hay sửa Compose của ứng dụng. Chưa mở rộng sang Swarm, Edge, Kubernetes, Podman, SFTP hoặc tải ngược S3/Loki/Elasticsearch.

## 2. Monitoring

### 2.1. Người dùng sẽ thấy gì?

| Vị trí dự kiến | Nội dung | Hành động |
| --- | --- | --- |
| Sidebar → Global Monitoring | Danh sách môi trường được phép xem, trạng thái kết nối, CPU, RAM, filesystem dữ liệu Docker, tuổi mẫu, nguồn. Bộ lọc theo nhóm, trạng thái và tên. | Chọn môi trường để mở chi tiết. Các tổng hợp ghi rõ phạm vi đã lấy mẫu. |
| Docker → Dashboard | Khối **Host health** nhỏ kèm lần đo gần nhất và liên kết **View monitoring**. | Mở trang chi tiết, không tự tải bảng Top. |
| Docker → Monitoring → Overview | CPU/RAM thực dùng, ổ sắp đầy, container unhealthy/restarting, xu hướng trong phiên. | Xem nguồn dữ liệu, thời gian mẫu, mở Storage hoặc Top services. |
| Top services / Containers | Top 5/10 theo CPU cores, RAM working set, Network RX/TX và Block Read/Write nếu có dữ liệu. Số replica, trạng thái và tỷ lệ đã đo. | Service → các replica → chi tiết container, logs, Network map nếu được cấp quyền. |
| Storage | Từng filesystem, mount point, dung lượng, phần trống, thời điểm lấy mẫu. Tình trạng quota archive và đồng bộ file ngày nếu có quyền. | Xem chi tiết mount hoặc mở Collectors. |

Tên và thông báo UI bằng tiếng Anh. Có trạng thái `Collecting`, `Partial`, `Stale`, `Unavailable`, `Offline` và `Access denied`. Phân biệt một host mất kết nối với host chưa bật nguồn metrics.

### 2.2. Nguồn và cách diễn giải

| Tín hiệu | Nguồn và cách tính | Quy tắc hiển thị |
| --- | --- | --- |
| CPU/RAM host | Dùng bộ đọc Linux của `api/docker/resourcemetrics` trên máy cần đo, CPU theo delta bộ đếm, RAM theo MemAvailable. | Hiển thị used/total, %, nguồn và timestamp. Khi chỉ biết capacity, usage là `Unavailable`. Không cộng các container để suy ra toàn host. |
| Filesystem | Đọc thống kê filesystem trên host. Agent cũ có thể chỉ có phân vùng Docker. | Loại trùng cùng filesystem. Không cộng dung lượng bind/volume trùng nhau. Có thể cảnh báo khi còn dưới 10% qua 2 mẫu liên tiếp. |
| CPU/RAM service | Docker stats qua proxy hiện có. Nhóm theo environment, project/stack và service. Container độc lập có nhóm riêng. | Cộng cores và working set trong cùng lượt, không cộng phần trăm quota. Sắp xếp sau phân quyền. Hiện `Measured 22 of 30` nếu thiếu mẫu. |
| Network, Block I/O | Bổ sung các bộ đếm còn thiếu vào Stats DTO. Tính delta bytes theo thời gian thực giữa hai mẫu cùng container và lần khởi động. | Hiện B/s. Mẫu đầu, reset, thiếu device hoặc counter giảm thì chờ mẫu mới. Tách tốc độ I/O khỏi số GB đang lưu. |
| Sức khỏe | Trạng thái từ Docker và tuổi mẫu. Tách queue, delivery và lỗi publish log khỏi sức khỏe container. | Đề xuất đánh dấu stale sau 2 chu kỳ dự kiến. Mặc định chỉ báo trên UI, chưa gửi thông báo ra ngoài. |

Giữ tối đa 60 mẫu trên RAM theo phiên với timestamp thật, xóa khi đổi tài khoản hoặc mất quyền. Đồ thị có khoảng trống nếu tab bị ẩn. Không hứa lịch sử 24 giờ khi không có bộ thu liên tục. Nếu cần lịch sử dài có thể thêm nguồn Prometheus/Grafana sau.

### 2.3. API, tải và phân quyền

```mermaid
flowchart LR
    A[Global Monitoring và Dashboard] --> H[Host metrics API]
    B[Environment Monitoring] --> H
    B --> T[Workload summary API]
    H --> C[Phân quyền và cache theo phạm vi]
    T --> C
    C --> P[Docker proxy có kiểm tra quyền]
    C --> L[Bộ đọc Local Linux]
    C --> R[Host metrics trên Agent hỗ trợ]
```

- **Host** dùng lại `GET /api/endpoints/{id}/metrics`. Global chỉ tải trang đang xem, đề xuất 10 môi trường/trang, tối đa 3 môi trường đồng thời. Không truy vấn toàn bộ container từ trang Global.
- **Top** thêm `GET /api/endpoints/{id}/monitoring/metrics?view=workloads`. Một request từ trình duyệt cho mỗi lượt của một môi trường. Server lấy danh sách container được phép xem, nhóm và lấy stats có giới hạn. Có thể trả cả top service và container từ cùng bộ mẫu. Giữ `GET /api/endpoints/{id}/containers/{containerId}/metrics` cho chi tiết.
- **Giới hạn thật ở Docker**. API tổng hợp vẫn có thể cần một số lần gọi stats theo từng container. Dùng chung giới hạn hiện có 6 lần đọc đồng thời, khởi điểm 3 mỗi host, tối đa 30 container mỗi lượt, ngân sách 12 giây. Luân phiên nhóm chưa đo. Khi thiếu dữ liệu, chỉ xếp hạng nhóm đã đo đủ replica và ghi rõ phạm vi. Không thay mẫu cũ bằng 0. Không chạy `/system/df` trong vòng lấy Top. Tải dung lượng Docker theo nhu cầu, cache tối thiểu 60 giây.
- **Quy tắc thời gian**. Lượt đầu chạy khi hiển thị. Chỉ đặt lịch tiếp sau khi toàn bộ lượt hiện tại thành công hoặc kết thúc do lỗi. Cho chọn 30, 60, 120, 300 giây hoặc Off. Lượt bắt đầu 10:00:00, hoàn tất 10:00:08 thì sớm nhất 10:00:38 mới lấy lại. Focus, reconnect, nút refresh, đổi tab và mount lại không bỏ qua thời gian chờ. Không chạy nền khi tab ẩn. Lỗi lặp lại thì tăng khoảng chờ đến tối đa 5 phút. Áp dụng cả các ô cũ tại Home, Environments và Containers, không sửa timer riêng của ACK Vector.
- **Giảm tải nhiều người xem**. Dùng chung query key theo phạm vi, singleflight, cache giới hạn kích thước và thời điểm được phép đo lại ở server. Chỉ dùng lại số đo sau khi kiểm tra quyền hiện hành. Nhiều tab không được tạo nhiều lần lấy mẫu Docker cho cùng khóa trong cửa sổ chờ.
- **Quyền**. Áp dụng `environment.view`, `metrics.view` và `containers.view` khi xem workload, theo role và quyền từng resource. Các route mới cần cập nhật cả phân loại feature và danh sách route được phép. Kiểm tra lại quyền object trước khi trả dữ liệu cache. Không lộ tên, tổng, top hay nhãn của stack ngoài phạm vi. Không trả env, command hoặc nhãn thô.
- **Agent bổ sung**. Thêm khả năng đọc metrics trong bản custom Agent được build ở `deploy/standalone/agent`. Dự kiến route nội bộ `GET /host/metrics` qua kênh Agent hiện có. Trả DTO giới hạn trường, có version và cờ capability. Bật theo host với mount chỉ đọc cần thiết, không mở cổng public. Dùng chung logic tính toán với Local, kiểm thử cùng fixture. Probe ở server theo từng daemon, cache khả năng hỗ trợ. Khi chưa hỗ trợ thì giữ capacity và Docker storage nếu có. Không đọc dữ liệu của Portainer Server thay cho Agent. Cập nhật hướng dẫn Compose, kiểm tra endpoint proxy và test cả cặp phiên bản cũ/mới.

## 3. Chọn mount cho Managed Vector

### 3.1. Vị trí cấu hình

**Log mappings → Collectors → chọn environment → Container settings → Export storage**. Chỉ Global Admin chọn nguồn. Target cố định `/exports`. Thông tin trên UI ghi rõ tên environment và Docker host đích. Với Agent, mọi đường dẫn host đều thuộc máy chạy Docker Agent đó.

| Chế độ | Cấu hình | Tác dụng |
| --- | --- | --- |
| Managed volume | Mặc định, giữ volume Portainer tạo | Tương thích các collector hiện tại. Có thể chỉ bật Daily files để đưa bản ngày ra host. |
| Host directory | Ví dụ `/srv/portainer/logs/archive` | Bind mount thư mục có sẵn trên Docker host vào `/exports`. Cây thư mục gốc theo giờ xuất hiện trên host. |
| Existing volume | Chọn Docker volume local dành riêng cho log trên daemon đích | Dùng lại volume do quản trị viên cấp. Chọn volume không tạo ra đường dẫn host tùy ý. |

Đề xuất ví dụ cho môi trường `prod-db`. Hai thành phần nhìn thấy kho archive qua hai mount khác nhau.

| Thành phần | Nguồn trên host | Target | Quyền |
| --- | --- | --- | --- |
| Vector ghi file trực tiếp | `/srv/portainer/logs/archive` | `/exports` | RW |
| Nếu bật HostWorker | Cùng nguồn archive | `/exports` | Vector RO, HostWorker RW duy nhất |
| Daily files worker | Cùng nguồn archive, hoặc volume đang dùng | `/archive` | RO |
| Daily files worker | `/srv/portainer/logs/daily` | `/daily` | RW |
| Daily files worker | Volume trạng thái riêng | `/state` | RW, tách khỏi queue Vector |

**Giữ nguyên cơ chế chặn `/exports` trong Add mount**. Chỉ cấu hình chuyên biệt được chọn nguồn cho target này. Không cấp quyền đổi đường dẫn host cho từng stack. Không ảnh hưởng đến mount chung của HAProxy, `/config` hoặc `/var/lib/vector`.

### 3.2. Vòng đời

1. **Install / Start**. Chạy `Check storage` qua Docker daemon đích. Xác thực env và HostID. Chỉ nhận thư mục riêng, tuyệt đối, có sẵn, thuộc vùng được quản trị viên cho phép. Kiểm tra volume còn tồn tại, loại driver và danh tính, không tự tạo lại khi chọn nhầm tên. Chặn đường dẫn hệ thống, source trùng hoặc lồng nhau kể cả alias, symlink và thư mục có dữ liệu không nhận dạng được. Nếu không xác minh được thì dừng. Thử ghi và xóa file kiểm tra của chính tác vụ với quyền writer thực, kiểm tra dung lượng. Không tự sửa owner của một thư mục có sẵn.
2. **Lưu**. Thêm `ExportMount` có version vào đăng ký collector, tách khỏi `Runtime.Mounts` và `LocalExportRoot`. Giữ `Volume` làm cơ sở tên volume quản lý config/data. Bản ghi cũ không có trường mới tiếp tục dùng cấu hình cũ. Lưu dấu nhận diện cho kho đích để phát hiện việc thay volume cùng tên, host hoặc filesystem. Cập nhật API, OpenAPI, SDK, UI, inspect và đối soát mount.
3. **Start Vector** dùng cấu hình đã lưu. Nếu người dùng đổi mount khi chuẩn bị Start, hiển thị `Recreate required` và cho xem kế hoạch thay thế. Docker không thể thay mount qua hot reload. Thay đổi rule thuần túy vẫn dùng cơ chế áp dụng config hiện tại.
4. **Collector đã chạy**. Kiểm tra backlog trước khi tắt rule, đợi xử lý xong dữ liệu đang chờ, dừng các rule, xác nhận cấu hình rỗng đã áp dụng và không còn route chờ, rồi Stop Vector. Khóa theo host, kiểm tra ContainerID/revision, lưu trạng thái thay thế, tạo container ứng viên và xác minh mount, quyền, worker liên quan trước khi Start. Khôi phục các rule đã chọn sau xác nhận. Không chạy đồng thời hai writer. Báo trước khoảng gián đoạn và khả năng thiếu log khi dừng.
5. **Kho cũ**. Mặc định giữ nguyên. Cho chọn đồng bộ file ngày từ kho cũ trước khi đổi, hoặc sao chép có kiểm chứng khi ngừng ghi. Chỉ chuyển khi kiểm tra được manifest, số byte và checksum. Không trộn hai bản sao của cùng phân vùng. Nếu lỗi, khôi phục registration, container và mount trước, kiểm tra lại trạng thái. Không xóa volume hoặc file của người dùng khi gỡ.
6. **Xác nhận**. Hiển thị riêng `Mount verified`, `Vector synced` và `Last delivered`. Với hot reload, kiểm tra revision, hash, ACK đúng operation và trạng thái áp dụng. Có thể đã áp dụng config nhưng chưa có log nào. Chỉ báo giao nhận sau khi có bằng chứng ghi thực tế.

**Ngoại lệ cần xử lý**. `LocalExportRoot` cũ có luồng handoff/return riêng, giữ chỉ đọc trong form cấu hình mới. Trình chạy `deploy/standalone/logstore/run.sh` hiện chỉ nhận volume quản lý ở chế độ RO trên Vector. Chặn thay mount cho HostWorker cho đến khi cập nhật cả trình chạy, xác minh worker gắn với đúng container mới, UID/GID và thư mục chuyên dụng 0700. Không tự hạ xuống ghi trực tiếp khi thiếu worker.

## 4. File phẳng theo ngày từ log đã thu

### 4.1. Chọn cách ghi

| Cách làm | Log mới | Log có sẵn | Tác động |
| --- | --- | --- | --- |
| Đổi file sink của Vector thành `<alias>_%Y%m%d.jsonl` | Có thể ghi ngay nếu Vector là writer | Không tự đọc lại file cũ | Cần sửa cách kiểm tra tên, retention, replay và luồng HostWorker nếu dùng thay kho hiện tại. |
| Thêm sink ngày song song | Gần thời gian thực | Cần quy trình bù riêng | Có thêm writer, xử lý nghẽn, quota và nguy cơ trùng nếu sync vào cùng file. |
| **Đọc kho giờ và xuất file ngày** | Có, theo lịch hoặc Sync now | Có, trong thời gian còn lưu | Giữ định dạng cũ, tránh thay đường ghi và hàng đợi Vector. Cần thêm dung lượng và một tác vụ nhẹ trên host. Đề xuất chọn. |

```mermaid
flowchart LR
    D[Docker logs] --> V[Managed Vector]
    V --> F[Filter và output fields]
    F --> W[File sink hoặc HostWorker]
    W --> A[Archive theo giờ UTC]
    A -->|Chỉ đọc| S[Daily files worker]
    S -->|File tạm và đổi tên| O[Thư mục daily trên Docker host]
    S --> M[Manifest và trạng thái]
    P[Portainer qua Local hoặc Agent] -.->|Lịch và yêu cầu sync| S
    M -.->|Trạng thái| P
```

Tách **đường dữ liệu** khỏi **đường điều khiển**. Triển khai worker theo yêu cầu trên từng daemon có bật Daily files, cùng bộ phát hành và CI, có phiên bản tương thích. Dùng tiến trình riêng để cả collector không có HostWorker vẫn dùng được. Không cần Docker socket, network public, quyền Portainer hay chuyển log qua Server. Gắn nhãn loại trừ thu thập. Server dùng Docker API sẵn có qua Local/Agent để ghi cấu hình và lệnh vào volume điều khiển riêng, đọc kết quả giới hạn trường. Worker chỉ nhận cấu hình có revision, xác nhận chính xác job ID và revision, tiếp tục chạy lịch đã nhận khi Server hoặc Agent tạm mất kết nối. Khi chưa nhận ACK, UI giữ trạng thái Pending hoặc Unknown.

### 4.2. Ví dụ PostgreSQL chỉ xuất App A

Giả sử rule Host đã lọc App A trước khi xuất JSONL. Người dùng chọn đúng rule và phiên bản trong **Stack → Logs → Archive export → Daily files** hoặc **Log mappings → Daily files**. Nếu một rule toàn stack có nhiều service, yêu cầu chọn service hoặc alias riêng. Giao diện hiển thị trước tên, thư mục và múi giờ.

| Thiết lập | Ví dụ đề xuất |
| --- | --- |
| Source | `prod-db / postgres / postgres / App A / v3` |
| Daily destination | `Daily reports` do admin ánh xạ tới `/srv/portainer/logs/daily` trên host của collector |
| Filename | `postgres_app_a`, bắt buộc duy nhất trong thư mục đích cho một nguồn và schema |
| Pattern | `{name}_{YYYYMMDD}.{ext}`, có tùy chọn bỏ đuôi để được đúng `filename_yyyymmdd` |
| Timezone | Mặc định UTC theo archive. Ví dụ chọn `Asia/Ho_Chi_Minh` |
| Schedule | 00:15 sau khi hết ngày, cho phép chỉnh theo múi giờ đã chọn |
| Historical sync | `Preview → Sync now` theo ngày hoặc khoảng thời gian, mặc định chỉ ngày đã kết thúc |
| Retention | Ví dụ archive 7 ngày, file ngày 30 ngày. Không bật xóa tự động nếu chưa xác nhận. |

```text
/srv/portainer/logs/daily/postgres_app_a_20261214.jsonl
/srv/portainer/logs/daily/postgres_app_a_20261215.jsonl
```

Mỗi dòng giữ nguyên các trường đã xuất, ví dụ `datetime`, `event_action`, `query_string`, `status`, `user`. Không đọc lại stdout và không áp lại mapping hiện tại lên dữ liệu quá khứ. Nếu file cũ chứa cả A và B nhưng không còn trường phân biệt, không thể tách A một cách đáng tin cậy. Không hỗ trợ backfill từ log đã bị xóa hoặc chỉ có trên Loki, S3 hay Elasticsearch trong phạm vi này.

**Ngày** dựa trên timestamp Docker của phân vùng gốc. Không dùng thời gian job chạy, mtime hoặc tự suy đoán từ tên field. Với UTC+7, ngày 15/12/2026 tương ứng khoảng `[2026-12-14 17:00Z, 2026-12-15 17:00Z)`. Hỗ trợ UTC và Asia/Ho_Chi_Minh trước vì ranh giới ngày khớp ranh giới file giờ UTC. Múi giờ lệch nửa giờ hoặc ngày theo thời gian nghiệp vụ cần timestamp tin cậy trên từng bản ghi.

### 4.3. Đồng bộ có thể chạy lại

1. **Preview**. Chỉ đọc dưới archive của environment, destination, stack/container, service, rule và phiên bản đã chọn. Xác minh daemon, quyền, nguồn thật và đường dẫn. Chấp nhận file giờ đúng mẫu và segment `.replay-…` đã hoàn tất, loại `manual/`, file tạm và lối tắt. Rule hiện chỉ giữ một bản `Previous`. Với phiên bản cũ hơn cần kiểm kê archive và xác nhận nguồn/schema trước khi ghép, không phỏng đoán.
2. **Lập kế hoạch theo ngày**. Dùng alias đơn giản, không nhận đường dẫn, template tự do hay VRL. Khóa theo thư mục đích thật và tên file. Chặn dùng chung tên cho hai rule, trộn phiên bản khác schema và ghi đè file ngoài quản lý. Khi đổi mapping giữa ngày, đề xuất alias có hậu tố phiên bản hoặc chuyển từ ngày tiếp theo.
3. **Tạo bản ngày**. Ghi manifest gồm danh tính nguồn, phiên bản, danh sách segment, kích thước, mốc sửa, checksum, số bản ghi và trạng thái. Sắp xếp theo giờ và tên segment ổn định. Truyền tuần tự qua bộ đệm giới hạn, giữ nguyên bản ghi giống nhau hợp lệ. Không hứa thứ tự tuyệt đối giữa replica hoặc exactly-once từ Docker. Bản đầu hỗ trợ JSONL, sau đó CSV/TSV với bộ đọc hiểu dấu nháy, xuống dòng và delimiter của từng version.
4. **Công bố**. Kiểm tra dung lượng trước, khóa từng đích, ghi file tạm trên cùng filesystem, kiểm tra lại nguồn, số bản ghi và checksum, đồng bộ file, đổi tên nguyên tử và đồng bộ thư mục. Ghi trạng thái bền vững trước/sau đổi tên để đối chiếu khi crash. Nếu nguồn thay đổi khi đọc, hủy bản tạm rồi thử lại. Không nối mù vào file đã có. Cùng snapshot chạy lại cho cùng kết quả, không làm tăng số dòng. Nếu file đích bị sửa bên ngoài, dừng và báo xung đột.
5. **Log muộn**. Mỗi lượt kiểm tra lại 48 giờ gần nhất và các ngày còn chờ. Nếu có segment mới hoặc thay đổi, dựng lại đúng ngày từ nguồn đầy đủ. Nếu một phần nguồn đã hết hạn, giữ bản ngày tốt trước, báo `Incomplete` và nêu lý do. Không phân biệt được giờ không có log với dữ liệu đã mất thì hiển thị `Coverage unknown`. Ngày hiện tại chỉ xuất bản tạm `.partial` theo yêu cầu. Nếu ứng dụng cần `tail -f` liên tục, thiết kế luồng append có checkpoint riêng ở giai đoạn sau, tránh đọc lại cả ngày mỗi phút.
6. **Retention và lỗi**. Chỉ xóa file do chính worker quản lý với manifest hợp lệ và chính sách đã duyệt. Hỗ trợ preview số file/byte sẽ xóa. Kỳ giữ archive cần dài hơn thời gian chờ chốt ngày, cửa sổ nhận log muộn và thời gian khắc phục sự cố. Không tự xóa archive sau sync. Không tự mở rộng quota khi lỗi. Tách filesystem hoặc đặt quota cho bản ngày và dự trù thêm một bản ngày tạm. Hết đĩa, mount mất, thiếu quyền hoặc Agent offline phải hiện nguyên nhân và lần thành công cuối. Giới hạn một job nặng mỗi host để tránh tranh I/O với Vector.
7. **Đối soát**. Tách `Sync configuration` (Vector), `Export now` (đọc log Docker theo khả năng của luồng cũ) và `Sync daily files` (đọc archive). Dashboard chỉ hiển thị trạng thái tổng hợp, không gửi nội dung log vào metrics. Nhật ký thao tác ghi actor, host, rule, khoảng ngày, job ID, byte, số dòng, kết quả. Nếu mục tiêu là máy khác, có thể giao file đã công bố cho một tiến trình chuyển file riêng, xác nhận checksum bên nhận trước khi báo giao thành công.

## 5. Trình tự triển khai và nghiệm thu

Hai nhánh có thể làm độc lập. M1 và L1 là hai mốc đầu tiên để người dùng xem thử. Các mã bên dưới là đề xuất cho kế hoạch này.

| Mốc | Hạng mục | Điều kiện hoàn thành |
| --- | --- | --- |
| M1 | Scheduler chung, Global Monitoring, Host health và Overview | Hai menu và liên kết Dashboard hiển thị đúng quyền. Test đồng hồ giả với lượt chậm, retry, ẩn tab, nhiều tab, đổi host và các bảng cũ. Không có request làm mới trước 30 giây sau khi nhận xong. |
| M2 | API tổng hợp, Top services, Containers, Storage, xu hướng và I/O | Test 1/30/100 container, replica trùng tên khác project, thiếu quyền, restart, counter reset. Đo số gọi Docker, thời gian, RAM và mức bao phủ. Không gọi storage nặng cho Top. |
| M3 | Host metrics Agent | Chạy trên hai daemon Linux độc lập. So sánh với dữ liệu cùng host theo cùng cửa sổ đo. Agent cũ hoặc thiếu mount vẫn dùng được và không nhầm host. |
| L1 | Preview, Sync now và backfill JSONL từ volume đang có sang host | Không đổi container Vector. PostgreSQL chỉ App A, không có App B, đúng hai biên ngày. Chạy lại hai lần kiểm tra số dòng và checksum. Giữ bản ghi trùng hợp lệ. |
| L2 | Export storage trên Local/Agent và luồng thay container | Cài mới, thay mount, mất kết nối, restart, rollback, không xóa volume cũ. Kiểm thử cả worker và Local handoff trước khi cho phép đường tương ứng. |
| L3 | Lịch tự chạy tại host, log muộn, retry, quota, retention và trạng thái trên UI | Test Agent/Server offline lúc qua ngày, đĩa đầy, lỗi giữa ghi và đổi tên, nguồn hết hạn, tên đụng nhau và thay schema. Không công bố file thiếu thay bản tốt. |
| L4 | CSV/TSV và hoàn thiện phát hành | Test multiline, escaping, delimiter, replay và file thủ công. Go, Vitest, build UI, OpenAPI/SDK, CI image worker, tài liệu vận hành và thử nâng/hạ phiên bản. |

**Phát hành**. Bật thử trên một Local và một Agent, ưu tiên đồng bộ từ kho có sẵn. Đối soát hai lần qua ngày trước khi bật rộng. Mặc định chức năng ghi mới và tự xóa đều tắt. Khi quay lui, dừng lịch, giữ archive và manifest, khôi phục collector đã xác nhận. Không phát hành tag khi mới duyệt thiết kế.

## 6. Điểm sửa trong repo

- Monitoring — `api/docker/resourcemetrics/`, `api/http/handler/endpoints/resource_metrics.go`, `api/http/security/`, `deploy/standalone/agent/`, `app/react/docker/components/ResourceUsage/`, `app/react/docker/DashboardView/`, `app/react/sidebar/`, route Angular và React.
- Mount — `api/stacks/logexport/managed.go`, `api/http/handler/stacks/log_collector.go`, `log_registry.go`, `log_image.go`, `log_handoff.go`, `deploy/standalone/logstore/run.sh`, `app/react/portainer/log-mappings/CollectorPanel.tsx`. Giữ vùng dành riêng trong `api/docker/runtimeoptions/options.go`.
- Daily files — đề xuất `api/cmd/logsync/`, logic đọc và đối soát tại `api/stacks/logexport/`, API quản lý job trong `api/http/handler/stacks/`, `HostExport.tsx` và `LogMappingsView.tsx`. Đối chiếu `collector.go`, `storage.go`, `retention.go`, `worker_linux.go` và `log_replay.go`.
- Tài liệu hiện hành — [Metrics](METRICS.md), [Managed Vector](LOG-AGENT.md), [Host export](LOG-MAPPINGS.md), [HostWorker](LOG-VECTOR-11H.md), [Delivery và retention](LOG-VECTOR-11I.md).
