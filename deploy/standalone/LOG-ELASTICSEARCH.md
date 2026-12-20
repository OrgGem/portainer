# Gửi log container tới Elasticsearch qua Vector

Nếu đã có Vector trên host, xem [Kết nối External Vector](LOG-EXTERNAL-VECTOR.md) để dùng chung giao diện mapping và hot reload qua Agent.

Global Admin cấu hình **một kết nối Elasticsearch 8 cho mỗi môi trường**. [Managed Vector](LOG-AGENT.md) hoặc [External Vector](LOG-EXTERNAL-VECTOR.md) trên Docker Standalone Linux gửi log thẳng từ host đến Elasticsearch qua HTTPS. Hỗ trợ Docker Local qua Unix socket và Portainer Agent. Luồng Local tích hợp sẵn và collector chuyển tiếp còn dùng thư mục Host cũ chưa hỗ trợ đích này.

## Kết nối từ giao diện

1. Mở **Log mappings → Collectors**. Chọn môi trường, kiểm tra Vector đã cài đặt, đang chạy và đã đồng bộ.
2. Mở **Log mappings → Elasticsearch**, chọn lại đúng môi trường và đặt **Connection name**. Nhập địa chỉ HTTPS mà container Vector trên host truy cập được, ví dụ `https://search.example.org:9200`. Không thêm `/_bulk`, thông tin đăng nhập, query hoặc fragment vào URL. Nếu dùng CA nội bộ, cấu hình trust store cho container Vector. Giữ xác minh TLS.
3. Nhập **Index prefix**, ví dụ `checkout`. Dùng 1–63 chữ thường ASCII, số, gạch ngang hoặc gạch dưới, bắt đầu bằng chữ hoặc số. UI hiển thị mẫu index theo ngày UTC, ví dụ `checkout-env-2-YYYY.MM.DD`.
4. Trong **Authentication**, chọn **Elasticsearch API key** và dán giá trị `encoded` do Elasticsearch cấp, không kèm tiền tố `ApiKey`. Nếu hạ tầng HTTPS đã xác thực và giới hạn quyền của host, chọn **Managed by HTTPS gateway**.
5. Chọn **Save connection** rồi **Test connection**. Kiểm tra diễn ra từ chính container Vector và gọi `GET /_cluster/health`. Việc lưu và kiểm tra kết nối không bật gửi log.

Khóa cần quyền ghi bằng thao tác Bulk `index` trên mẫu index được phép, ví dụ `checkout-env-2-*`. Nếu để Elasticsearch tạo index hoặc tự thêm trường thì cần quyền tương ứng như `auto_configure`. Kiểm tra sức khỏe cluster cần quyền `monitor` hoặc quyền tương đương ở gateway. Một khóa chỉ có quyền ghi có thể gửi được log dù kiểm tra sức khỏe thất bại. Kiểm tra thành công cũng chưa xác nhận quyền ghi và kiểu của từng trường.

### Khóa và thay đổi đích

- API chỉ trả về trạng thái đã đặt khóa. Portainer lưu tham chiếu trong đăng ký collector. Khóa nằm trong file riêng với quyền `0600` trên volume cấu hình của host. Vector đọc khóa bằng file secret backend. Người có quyền quản trị Docker trên host có thể truy cập volume này. Bảo vệ volume và bản sao lưu như dữ liệu nhạy cảm.
- Dừng các rule Elasticsearch và đợi xác nhận từ Vector trước khi sửa hoặc xóa kết nối. Để trống ô khóa khi sửa cùng endpoint để giữ khóa cũ. Nếu đổi endpoint, phải nhập lại khóa khi dùng API key. Khi xoay khóa trên cùng đích, có thể mở và bật lại mapping đã dừng. Gỡ kết nối xóa file khóa khỏi host, việc thu hồi khóa thực hiện tại Elasticsearch.
- Đích do máy chủ cấp qua biến môi trường tiếp tục có ưu tiên và chỉ đọc trên giao diện. Không cần khai báo biến đích nếu dùng cấu hình UI.

## Chọn container và định nghĩa tài liệu

1. Vào **Stacks → tên stack → Log export → Elasticsearch indexing**. Với container độc lập, mở **Log export** của container đó. Các container Compose dùng cấu hình của stack.
2. Trong **Elasticsearch scope** chọn cả stack hoặc một service. **All replicas in scope** bao gồm replica mới. **Selected containers** chỉ gửi từ các Docker ID đã chọn. Container được tạo lại có ID mới và phải chọn lại. Mỗi collector giới hạn tổng cộng 32 tuyến đang hoạt động trên tất cả các đích.
3. Chọn **Elasticsearch input**. Chế độ tự động giữ schema tiêu chuẩn cho các quy tắc cũ. Để tự chọn trường, dùng **Elasticsearch document → Custom fields** với Plain text, JSON, Nginx / Apache access hoặc PostgreSQL jsonlog.
4. Dùng **Read recent logs** hoặc **Paste logs**, chọn sự kiện rồi thêm các trường từ **Detected fields**. Chỉnh **Output name**, **Type** và **Default**. Có thể dùng **Copy mapping and filter from** để sao chép từ quy tắc archive cùng nguồn. Bản sao được chỉnh sửa độc lập.
5. Dùng **Add condition** khi muốn lọc theo trường nguồn. Các điều kiện chạy trước khi đổi tên và chuyển kiểu. Xem **Elasticsearch document preview**. Với bộ lọc regex, Vector quyết định kết quả khớp khi xuất.
6. Nhấn **Start sending to Elasticsearch**. Chờ Vector xác nhận phiên bản cấu hình. Kiểm tra **Log mappings** để xem nguồn, đích và số replica. Khi cần sửa, chọn **Stop Elasticsearch export** trước. Tránh để rule toàn stack và rule service chồng nhau nếu dùng lọc, mapping tùy chỉnh hoặc chọn từng replica.

Vector gửi sự kiện stdout và stderr mới từ lúc bật. File Host đã lưu trước đó không được nhập lại. Loki, Host và S3 có quy tắc riêng.

### Ví dụ mapping và bộ lọc

Dán sự kiện sau vào **Plain text**.

```text
INFO checkout user=app_a status=201 duration=12.5 ok=true note="order placed"
```

Đặt điều kiện `app.user` **Equals** `app_a`. Để chỉ gửi bốn trường ứng dụng, tắt các cột khác và chọn như sau.

| Source | Output name | Type | Giá trị trong tài liệu |
| --- | --- | --- | --- |
| `app.status` | `http_status` | integer | `201` |
| `app.duration` | `duration_ms` | number | `12.5` |
| `app.ok` | `success` | boolean | `true` |
| `app.note` | `description` | string | `"order placed"` |

Mỗi trường nằm ở cấp gốc của tài liệu JSON. Giá trị thiếu hoặc sai kiểu dùng giá trị mặc định, sau đó là `null`. Có thể chọn kiểu `timestamp` cho một trường ngày giờ RFC 3339. Xem [giới hạn khi tách văn bản](LOG-MAPPINGS.md#tách-trường-từ-văn-bản-và-ghi-file-log).

Vector luôn thêm `@timestamp` từ Docker, `environment_id`, `stack_id`, `service`, `container_id`, `container_name` và `stream`. Trường chỉ dùng để lọc như `app.user` không tự xuất hiện trong tài liệu. Chỉ thêm `message` nếu muốn gửi cả nội dung gốc. Tránh gửi dữ liệu có thông tin xác thực, thông tin cá nhân hoặc SQL nhạy cảm.

## Xác minh trên Elasticsearch

Portainer định nghĩa trường và kiểu giá trị gửi đi. Kiểu index cuối cùng do Elasticsearch quyết định theo mapping hiện có, index template và cơ chế dynamic mapping. Các rule cùng môi trường ghi chung index theo ngày nên cần thống nhất kiểu cho từng tên trường. Muốn dùng kiểu cụ thể như `ip`, `keyword` hoặc `double`, hãy đặt index template phù hợp trên Elasticsearch trước khi tạo index. Không thay đổi kiểu của trường đã tồn tại bằng cách đổi kiểu trong UI.

Sau khi tạo sự kiện mới, có thể chạy truy vấn sau trong Kibana Dev Tools. Thay prefix và ID môi trường cho phù hợp.

```http
GET checkout-env-2-*/_mapping

GET checkout-env-2-*/_search
{
  "query": {
    "bool": {
      "filter": [
        {"term": {"http_status": 201}},
        {"term": {"success": true}},
        {"range": {"duration_ms": {"gte": 12, "lte": 13}}}
      ]
    }
  }
}
```

Kiểm tra đúng `container_id` và thời điểm, thử thêm sự kiện phải bị loại. **Synced** xác nhận cấu hình đã áp dụng ở Vector. Để xác minh từng tài liệu đã ghi thành công, kiểm tra phản hồi Bulk, lỗi của Vector và kết quả truy vấn. Grafana có thể dùng datasource Elasticsearch với mẫu index trên và trường thời gian `@timestamp`.

Vector dùng Bulk v8, lô tối đa 1 MiB hoặc 2 giây. UUID dùng làm `_id` khi retry cùng lô. Đọc lại nguồn có thể tạo ID mới. Có thể thêm `"Elasticsearch":{"DiskMiB":300,"WhenFull":"block"}` vào mục host trong [PORTAINER_VECTOR_STORAGE](LOG-VECTOR-11H.md) khi chuẩn bị collector. Cấu hình retention bằng ILM tại Elasticsearch.

## Cấu hình máy chủ hiện có

Ví dụ cho môi trường 2 với xác thực tại gateway. Sau khi thay biến môi trường, khởi động lại Portainer Server. [Compose overlay](compose.log-export.yaml) đọc `LOG_EXPORT_ELASTICSEARCH_TARGETS`. Dừng rule cũ và xác nhận lại trước khi đổi đích. Giới hạn 128 mục, mỗi môi trường một mục hợp lệ.

```dotenv
PORTAINER_VECTOR_HOT_RELOAD=2
PORTAINER_LOG_EXPORT_ELASTICSEARCH_TARGETS='[{"EnvironmentID":2,"Name":"Orders","Endpoint":"https://logs.example.org","IndexPrefix":"orders"}]'
```
