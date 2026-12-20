# Network map

Quản trị viên Portainer có thể mở **Network map** từ thanh bên hoặc **Networks → View map** của một môi trường Docker. Tính năng đọc dữ liệu Docker trực tiếp hoặc qua Portainer Agent và dùng API của Portainer cho cấu hình đã lưu. Không cần cài thêm thành phần trên host. Phiên bản này chưa hỗ trợ Edge Agent, Podman và Kubernetes.

## Chọn góc nhìn

Với Docker Standalone, **View on map** trên trang chi tiết stack, container hoặc network mở đúng môi trường và tài nguyên tương ứng. Nếu vào từ stack, xóa bộ lọc project để xem các stack khác. Khi vào từ sidebar, trang ưu tiên **Stacks** nếu phát hiện stack và dùng **Map** nếu chỉ có tài nguyên độc lập.

| Góc nhìn | Cách sử dụng |
| --- | --- |
| **Stacks** | Xem khung môi trường, nhóm Compose project, service và số replica đang chạy. Chọn service để xem danh sách replica. Chọn một replica để chuyển sang **Networks**. Bấm tiêu đề nhóm để thu gọn, bấm thẻ nhóm để mở lại. |
| **Networks** | Theo dõi network, IP, gateway, cổng host và cổng nội bộ từng container. Với khai báo trỏ tới service nhiều replica, thẻ service đại diện cho đích của khai báo. Xem các replica bên trong thẻ này. |
| **Infrastructure** | Vẽ thiết bị, cổng và dây, gắn với tài nguyên thật, lưu bố cục và chia sẻ cho quản trị viên. |
| **Inventory** | Bảng tài nguyên thật, hỗ trợ sắp xếp, 25 dòng mỗi trang. Tìm theo tên, image, IP hoặc port. Chọn một dòng để xem tài nguyên cùng các liên kết trực tiếp. |
| **Map** và **List** | Sơ đồ theo cột hoặc hàng với khoảng cách tùy chỉnh như trước, và danh sách quan hệ có thể mở thêm từng đợt 60 dòng. |

Stack và service hiển thị theo nhãn Docker, kể cả Compose project do công cụ khác tạo. Không dùng tên để khẳng định stack thuộc Portainer. Tác vụ one-off và container độc lập giữ riêng. Nếu Local và Agent trả về trùng ID container, trang cảnh báo về khả năng hai kết nối trỏ đến cùng host. Mỗi kết nối vẫn hiển thị tài nguyên của riêng nó.

## Infrastructure và chia sẻ sơ đồ

Chọn các môi trường, nhấn **Apply selection** và mở **Infrastructure**. Bản vẽ mới có một thẻ host cho mỗi kết nối. **Open diagram** liệt kê các sơ đồ bạn được phép xem trên Portainer này. Khi mở một sơ đồ đã lưu, trang chọn lại các môi trường của sơ đồ và tải inventory hiện tại.

1. Chọn **Add device** để thêm site, rack, switch, router, server, VPN hoặc dịch vụ ngoài. Dùng **Location** để xếp rack vào site và đặt thiết bị trong rack hoặc site. **Add port** thêm từng cổng, **+8** tạo nhanh tám cổng. Đặt tên riêng cho từng cổng trên cùng thiết bị. VLAN có thể để trống hoặc từ 1 đến 4094.
2. Chọn **Add cable**, chọn hai đầu và loại đường nối. Có thể nối đến một host, network hay container trong các môi trường đã chọn. Cổng vật lý có tên chỉ được gắn với một cáp đồng hoặc quang cùng lúc. Có thể vẽ vòng kết nối và các đường dự phòng. **Copy browser links** sao chép những liên kết cục bộ còn khớp vào bản nháp. Bản gốc trong trình duyệt vẫn giữ nguyên.
3. Kéo thiết bị hoặc dùng **Alt + phím mũi tên** để di chuyển. Dùng **Undo**, **Redo** hoặc **Auto layout** để sắp xếp lại. Chọn cáp để xem cổng và VLAN. Chọn một container hoặc network thật rồi nhấn **Show in Networks** để kiểm tra quan hệ Docker.
4. Đặt tên và nhấn **Save**. Các thay đổi chỉ tác động đến tài liệu trên Portainer. Nhãn **Documented** là thông tin tự khai báo. Một VLAN không tự tạo Docker network. Không có kết nối thử đến các địa chỉ, thay đổi container, HAProxy hay Vector.

Portainer chỉ lưu mô tả thủ công, tọa độ và tham chiếu tài nguyên theo ID trong từng môi trường. Nếu Docker tạo lại tài nguyên với cùng tên, đầu cũ mang nhãn **Stale**. Chọn đường nối và dùng **Edit cable** để gắn lại. Khi Agent mất kết nối, thử **Refresh** trước khi sửa. Môi trường bị thu hồi quyền hoặc bị xóa sẽ chặn mở sơ đồ liên quan.

### Phân quyền và revision

**Private** là mặc định. Chủ sở hữu dùng **Share** và **Update access** để cho quản trị viên có quyền trên tất cả môi trường trong sơ đồ xem hoặc sửa. Chỉ chủ sở hữu được đổi quyền và xóa bản gốc. **Copy link** tạo đường dẫn nội bộ yêu cầu đăng nhập. Người xem có thể thấy cả ghi chú, tạo bản sao riêng và tải bản xuất. Không ghi khóa truy cập hoặc mật khẩu vào ghi chú.

Mỗi lần lưu hoặc đổi quyền đều tăng revision. Nếu hai người cùng sửa, yêu cầu ghi dựa trên revision cũ nhận HTTP 409. **Save private copy** giữ thay đổi của bạn trong một sơ đồ riêng. **Reload diagram** tải phiên bản vừa được lưu. Không có chức năng khôi phục lịch sử revision.

API quản trị dùng `GET /api/network-maps` để liệt kê tên và thông tin quản lý, `POST /api/network-maps` để tạo mới. Đọc và cập nhật bằng `GET` hoặc `PUT /api/network-maps/{id}`. Khi tạo, gửi `revision` bằng 0, `access` bằng `private` và tài liệu `body` phiên bản 1. Khi sửa, gửi lại revision hiện tại. Xóa bằng `DELETE /api/network-maps/{id}?revision=N`. Mỗi thao tác đều kiểm tra quyền trên các môi trường liên quan.

### Xuất và nhập tệp

**Export** tạo bản xem trước từ các tài nguyên và quan hệ đang hiển thị. Mặc định tên và ID được thay bằng bí danh. **Include plain display names** chỉ giữ các tên đơn giản. Kiểm tra kỹ trước khi gửi, vì tên, cấu trúc mạng và số VLAN có thể tiết lộ thông tin nội bộ. Bản xuất loại bỏ ghi chú, địa chỉ, đường dẫn, nhãn liên kết và các tham chiếu không còn khả dụng.

| Định dạng | Nội dung |
| --- | --- |
| SVG hoặc PNG | Sơ đồ rút gọn, tối đa 256 nút và 500 liên kết. |
| CSV hoặc Markdown | Danh sách nút và liên kết trong phạm vi đã lọc. |
| JSON v1 trong Infrastructure | Thiết bị thủ công, vị trí, cổng, VLAN và liên kết giữa các thiết bị đó. Tên cổng được thay bằng bí danh. Các tham chiếu Docker và quyền chia sẻ bị loại bỏ. |

**Import** nhận tệp JSON v1 do **Infrastructure** xuất, mã hóa UTF-8, tối đa 512 KiB. Xem trước rồi chọn **Open private draft** để mở trong tập môi trường đang chọn. Gắn lại các tài nguyên Docker cần thiết và nhấn **Save**. Không nhập trực tiếp tệp dự án của Homelab Diagram. Mỗi sơ đồ lưu tối đa 32 môi trường, 200 thiết bị, 64 cổng mỗi thiết bị, 500 liên kết, 1.000 vị trí và 512 KiB cho yêu cầu ghi.

## Tích hợp dữ liệu Portainer

Từ **Stack details → View on map**, bật các nút trong thanh **Data layers**. Các lớp đều tắt khi mở trang. **Clear layers** trở về sơ đồ Docker cơ bản. Các ô trong chú giải chỉ thay đổi phần đang vẽ. Với nhiều môi trường, xem dòng tóm tắt và thời điểm lấy dữ liệu của từng môi trường ở dưới thanh này.

| Lớp | Dữ liệu và cách đọc |
| --- | --- |
| **Managed stacks** | Đối chiếu tên project với một stack Docker Compose duy nhất trong cùng môi trường. Khi khớp, bảng chi tiết ghi ID, thời điểm tạo và có **Open stack**. Tên project là gợi ý điều hướng, không quyết định quyền truy cập. |
| **HAProxy** | Hiển thị container gateway nếu tìm được theo ID, listener, rule HTTP hoặc SNI, backend và cổng. Xem thêm canary, trọng số, maintenance, TLS hoặc đích ngoài khi có. Nguồn là revision đã áp dụng. Route bị tắt, bản nháp và revision đang chờ không xuất hiện. Trạng thái container lấy riêng từ Docker. **Open traffic** mở cấu hình tương ứng. |
| **Observed** | Thống kê từ access log HAProxy theo route và khoảng thời gian. |
| **Changes** | So sánh hai revision định tuyến đã áp dụng trên cùng một môi trường. |
| **Vector** | Mỗi pipeline đại diện cho một rule. Đi từ service hoặc container tới pipeline và đích Host, S3, Loki hoặc Elasticsearch. Các pipeline có thể dùng chung collector. **Open log mappings** mở cấu hình. Trạng thái Enabled phản ánh rule đã bật. So sánh revision mong muốn và đã áp dụng, lần xác nhận gần nhất, số container đang chạy khớp với revision đó và trạng thái container collector. Draft, Stopped và Unlinked không chứng minh đang chuyển log. |
| **Volumes** | Hiển thị volume đang gắn sau khi đối chiếu tên và node Docker. Đường nối ghi đích trong container và RO/RW. Bind mount được tách theo container và chỉ hiện đường dẫn đích. Ẩn volume hạ tầng riêng của gateway và collector. **Open volume** mở thông tin volume trên môi trường đó. |

HAProxy và Vector tự bật **Managed stacks**. Khi khớp service, hệ thống kiểm tra ID stack và ngày tạo trong đúng environment. Stack mới trùng tên không được kế thừa liên kết cũ. Với Vector, rule chỉ định service ghi đè rule mặc định cho cùng nguồn và đích. Chỉ các replica có ID thuộc đúng lần bật rule trong revision đã xác nhận mới được tính vào **Last applied**. Khi không có xác nhận, giao diện hiển thị rõ trạng thái này.

### Monitoring theo tài nguyên

Chọn thẻ rồi mở **Monitoring**. Xem CPU, RAM, đĩa Docker của host và tuổi mẫu. Khi chọn service hoặc container đang chạy, xem thêm CPU, RAM và tốc độ RX/TX từ mẫu workload. Tốc độ cần hai mẫu. Khi thiếu replica thì không cộng một phần thành tổng. Nếu Docker tắt cgroup accounting hoặc Agent cũ không cung cấp chỉ số, giá trị tương ứng hiển thị **Unavailable**. Xem [cấu hình Monitoring](METRICS.md) để kiểm tra host mount.

Dữ liệu chỉ được tải khi mở phần này. Giao diện dùng lại cache Monitoring theo tài khoản, môi trường và node. Một lần lấy dữ liệu cần tối đa một truy vấn host và một truy vấn workload theo lô cho môi trường đang xem. Tự tải lại sau ít nhất 30 giây từ khi lượt trước kết thúc, dừng khi đóng hoặc ẩn tab. RX/TX là số liệu của container với mọi đích.

### Giám sát traffic qua HAProxy

Hai lớp **Observed** và **Changes** có thể bật riêng trong **Data layers**. Cả hai tự bật **HAProxy** và **Managed stacks** để tìm đúng route trong môi trường đang chọn. Mở bản đồ không tự bật ghi log hay thay đổi gateway.

1. Chọn Docker Standalone Linux kết nối qua socket Local hoặc Portainer Agent. Trong **Traffic**, kiểm tra gateway đã **Synced**. Nếu cần thu thập dữ liệu, bật **Write JSON access logs** cho route cần xem rồi áp dụng cấu hình. Log gốc có thể chứa IP và đường dẫn của client. Cân nhắc quyền đọc và chính sách giữ log Docker của host.
2. Vào **Network map → Stacks → Data layers → Observed**. Chọn **Window** là 1, 5, 15 hoặc 60 phút. Mặc định là 5 phút. **Refresh** lấy mẫu mới. **Auto-refresh** mặc định tắt, đợi ít nhất 30 giây sau khi lượt trước kết thúc và tạm dừng khi tab ẩn.
3. Mỗi môi trường hiển thị revision, thời gian lấy mẫu, khoảng thời gian thực tế và số route bật ghi log. Bảng xếp hạng theo số request HTTP hoặc phiên TCP đã kết thúc. Xem tốc độ trung bình trong khoảng lấy mẫu, mã 2xx đến 5xx cho HTTP, P95 thời lượng, số byte và lần thấy gần nhất. **Show more routes** mở thêm các dòng ngoài 5 route đầu.
4. Chọn tên route trong bảng để tìm trên sơ đồ. Thẻ route và bảng chi tiết hiển thị số liệu quan sát được, gồm cả canary khi có. Đường vào chỉ được đánh dấu khi xác định được một listener duy nhất. Gateway không xác nhận replica đã xử lý request. Các kết nối nội bộ đi thẳng giữa container, phiên chưa kết thúc và đường đi qua proxy khác nằm ngoài phạm vi này. Chưa có nguồn span để theo dõi xuyên dịch vụ.
5. Bật **Changes** để so sánh hai trong tối đa 20 revision HAProxy đã áp dụng ở từng môi trường. Dùng **From revision** và **To revision** để xem route thêm, xóa hoặc đổi listener, đích, trọng số, chế độ mạng, TLS, redirect, maintenance và ghi log. Chỉ route của bản hiện tại có thể mở trên bản đồ. Đây là lịch sử định tuyến, không bao gồm bản nháp, lịch sử triển khai ứng dụng hoặc số liệu của revision cũ.

**Độ phủ.** Mẫu lấy thời điểm Docker ghi log, từ đầu khoảng đã chọn hoặc giây đầu tiên sau khi gateway khởi động và xác nhận cấu hình, tùy mốc nào muộn nhất. Giây chứa lần chuyển cấu hình bị bỏ qua. Phiên dài bắt đầu trước reload nhưng kết thúc sau đó có thể được tính nếu backend và nhãn đích vẫn khớp, do log gốc không ghi revision. Đồng hồ host Docker và Portainer cần đồng bộ. Khi Docker đã xoay vòng hoặc xóa log, số liệu chỉ phản ánh phần còn lưu. Không thấy bản ghi chưa đủ để kết luận route không có traffic.

Mỗi lượt đọc tối đa 5.000 dòng stdout, 4 MiB dữ liệu Docker và 32 KiB mỗi dòng. **Partial** báo khi dữ liệu bị cắt hoặc có dòng không thể ghép chính xác. Giao diện ẩn tốc độ trong trường hợp này. Khi gateway dừng, thiếu quyền đọc log Docker, cấu hình chưa đồng bộ hoặc chưa bật ghi log, xem thông báo cạnh tên môi trường. Cấu hình đã lưu vẫn có thể xem độc lập khi được phép.

**API quản trị.** `GET /api/endpoints/{id}/topology/observed?window=300` trả thống kê theo route trong khoảng từ `From` đến trước `SampledAt` theo giây Unix. Chỉ chấp nhận `window` bằng 60, 300, 900 hoặc 3600. Backend đối chiếu host, container, image, chủ sở hữu và revision. Giới hạn 6 giây mỗi lượt và 6 lượt đọc đồng thời trên một Portainer. Không trả log thô, IP client, URL request hoặc header. Không gửi request thử tới ứng dụng. `GET /api/endpoints/{id}/topology?layers=history` chỉ đọc lịch sử cấu hình trong Portainer.

Để kiểm thử tích hợp, dùng một Docker host riêng chưa cài HAProxy managed và chuẩn bị các image theo hướng dẫn ở đầu `deploy/standalone/tests/network_map_observed_smoke.py`. Chạy từ thư mục gốc repo với tên image vừa build.

```sh
PORTAINER_TEST_IMAGE=portainer-flows:phase5 \
PORTAINER_TEST_AGENT_IMAGE=portainer-flows-agent:phase5 \
python3 deploy/standalone/tests/network_map_observed_smoke.py
```

### API chỉ đọc

`GET /api/endpoints/{id}/topology?layers=stacks,traffic,logs` dành cho quản trị viên có quyền trên môi trường Docker. Có thể yêu cầu từng lớp và bổ sung `history` khi cần. Bỏ tham số để đọc ba lớp mặc định, không kèm lịch sử. Phản hồi gồm `EndpointID`, `SampledAt` theo giây Unix, `Unavailable` và các trường đã yêu cầu đọc được. Trình xử lý chỉ đọc cấu hình lưu trong Portainer. Nó không chạy reconcile, thay revision, xác nhận sức khỏe đích, đọc nội dung log hay gửi request tới đích. Phản hồi loại bỏ raw Compose, biến môi trường, token, thông tin đăng nhập, chứng chỉ, đường dẫn lưu log và giá trị header.

Khi bật **Volumes**, bản đồ gọi thêm danh sách Docker volumes một lần mỗi môi trường, không inspect từng container. Khi bật các lớp cấu hình, bản đồ gộp chúng vào một yêu cầu topology mỗi môi trường. Nếu một lớp bị lỗi, các lớp còn lại có thể tiếp tục hiển thị. Nếu bị từ chối quyền, dữ liệu môi trường đó bị gỡ khỏi bản đồ. Chọn **Refresh** sau khi thay đổi quyền, mapping hoặc cấu hình.

## Xem sơ đồ

1. Chọn các môi trường cần đối chiếu rồi nhấn **Apply selection**. Mỗi môi trường có tên và ID riêng. Khi mở từ **Networks**, trang chọn sẵn môi trường hiện tại.
2. Tìm theo stack, service, container, network, IP hoặc subnet. Bật **Cross-environment only** để giữ lại các đường nối giữa môi trường. **Unused networks** hiển thị thêm các network chưa có liên kết trên bản đồ.
3. Chọn một tài nguyên để xem các liên kết đang hiển thị, địa chỉ IP theo network, thông tin container và cổng đã publish. Chọn tên tài nguyên ở đầu kia để xem tiếp. **Open container** và **Open network** mở trang chi tiết trên đúng môi trường.
4. Kéo nền sơ đồ để di chuyển, bấm **Fit** để thu vừa khung hoặc chuyển sang **List** để đọc từng liên kết. Nếu sau khi gom nhóm và lọc mà sơ đồ còn hơn 160 thẻ hoặc 400 liên kết, trang dùng danh sách phân trang. Thu hẹp tìm kiếm để xem lại sơ đồ.

### Bố cục và ảnh hưởng

- **Explorer** mở cây tài nguyên. Bật tắt các lớp trong chú giải để xem từng loại kết nối. **One hop** và **Two hops** giới hạn phạm vi quanh thẻ đang chọn.
- **Potential impact** truy ngược route HAProxy đã áp dụng, quan hệ Compose và Docker label kể cả khi có chu trình. Kết quả chỉ bao gồm dữ liệu khả dụng sau khi lọc. Dùng chung mạng không đồng nghĩa với có phụ thuộc.
- Bấm **Full screen** để mở rộng sơ đồ trong trang, bấm **Esc** để trở lại kích thước trước đó. Lựa chọn, mức zoom và lịch sử hoàn tác được giữ nguyên.
- Trong **Stacks** và **Networks**, **Auto layout** mặc định bật và dùng ELK trong Web Worker cùng origin. Tắt tùy chọn này để dùng lưới cơ bản. Trình duyệt ghi nhớ theo từng góc nhìn. Khi Worker không khả dụng hoặc quá 8 giây, sơ đồ tự dùng lưới cơ bản. Giữ file `elk-worker-0.12.2.min.js` cạnh các asset giao diện khi đóng gói.
- Kéo thẻ hoặc dùng Alt + phím mũi tên để ghim. **Pin**, **Unpin**, **Reset pins** và **Undo** chỉ thay vị trí trên sơ đồ. Đổi hướng tự sắp xếp sẽ bỏ ghim, có thể hoàn tác. Trình duyệt lưu hướng và tọa độ theo tài khoản, đường dẫn, tập môi trường và góc nhìn. Lịch sử hoàn tác tối đa 30 bước trong phiên xem.
- Giữ quan hệ tại service khi có nhiều replica để tránh nhân số liên kết giữa từng cặp. Khi đủ chỗ, nhãn ×N biểu thị số nguồn đã gom. Xem phạm vi và thông tin từng replica trong **Evidence**. Thẻ service giữ khóa theo project và service, thẻ container dùng ID Docker.

### Nguồn liên kết

| Đường nối | Cách xác định |
| --- | --- |
| Network membership | Docker liệt kê network trong cấu hình của container. Nếu thiếu ID, tên phải là duy nhất trong môi trường. Container đã dừng vẫn có thể còn cấu hình network. |
| Shared namespace | Docker báo network mode dùng chung namespace với container khác. |
| Shared overlay | Hai môi trường báo cùng ID network với driver `overlay` và scope `swarm`. Nếu có nhiều môi trường, sơ đồ nối các bản ghi về một bản đại diện. |
| Compose dependency | Nhãn `com.docker.compose.depends_on` trỏ đến service trong cùng project và môi trường. |
| Docker label | Người triển khai chỉ định đích bằng nhãn `io.portainer.network-map.links`. |
| Manual link | Người xem thêm ghi chú trong trình duyệt. |

Các đường nối mô tả cấu hình triển khai hoặc ghi chú thủ công. Dấu **Observed** cho biết gateway đã ghi nhận traffic khớp với route trong khoảng lấy mẫu. Bản đồ không chủ động kiểm tra khả năng truy cập. Hai mạng bridge trùng tên, trùng subnet hoặc có container publish cùng cổng vẫn độc lập.

## Ví dụ từ ứng dụng đến PostgreSQL ở môi trường khác

Ở môi trường đích, chọn container PostgreSQL và xem **Label target**. Giả sử môi trường có ID `2`, project Compose là `data` và service là `postgres`. Thêm nhãn vào service nguồn trong Compose của stack ứng dụng.

```yaml
services:
  api:
    labels:
      io.portainer.network-map.links: "2/data/postgres"
```

Sau khi triển khai stack nguồn, chọn cả hai môi trường rồi tải lại bản đồ. Mọi replica của service đích có nhãn Compose tương ứng đều được hiển thị. Nếu cần trỏ theo tên cụ thể, dùng `2/@container/pg-primary` hoặc `2/@network/backend`. Tên trong môi trường đích phải xác định duy nhất một tài nguyên. Có thể khai báo nhiều đích cách nhau bằng dấu phẩy và đặt nhãn trên container hoặc network nguồn.

Để ghi chú mà không cần triển khai lại, vào **Manual links**, chọn **From**, **To**, nhập **Link name** rồi nhấn **Add link**. Dữ liệu lưu trong trình duyệt theo tài khoản Portainer và ID tài nguyên. Nếu tài nguyên được tạo lại với ID mới, xóa ghi chú cũ bằng **Remove** rồi tạo ghi chú mới. Để chia sẻ, dùng nhãn Docker hoặc sao chép sang **Infrastructure** rồi lưu sơ đồ.

## Tải dữ liệu

Ở chế độ cơ bản, mỗi lần tải trang gọi hai API danh sách cho mỗi môi trường đã chọn, tối đa ba môi trường đồng thời. Khi mở môi trường lần đầu, Docker proxy của Portainer có thể gọi thêm `/version` để chọn phiên bản API. **Auto-refresh** mặc định **Off**. Các mốc 30, 60 hoặc 120 giây tính từ lúc lượt tải trước kết thúc. Tạm dừng khi tab ẩn hoặc đang chọn lại môi trường. Nhấn **Refresh** để cập nhật sau khi thay đổi stack hoặc khi Agent kết nối lại. Môi trường lỗi được ghi rõ và các môi trường còn lại vẫn hiển thị. Nếu có tham chiếu chưa giải quyết, kiểm tra cả hai môi trường đã được chọn, tên project, service và ID network.
