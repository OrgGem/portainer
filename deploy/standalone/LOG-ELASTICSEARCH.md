# Phase 12 · Elasticsearch qua Vector

## Cấu hình

Dùng cho Docker Standalone Linux với [collector Local hoặc Agent](LOG-AGENT.md) do Portainer quản lý. Cần một cổng HTTPS được phê duyệt, chuyển tiếp Elasticsearch 8 Bulk và cho phép host gửi dữ liệu. Dùng chứng chỉ được container Vector tin cậy. Việc xác thực và giới hạn ghi vào index thuộc về hạ tầng phía cổng. Portainer không cấp khóa Elasticsearch cho Vector. Luồng Local tích hợp sẵn và collector chuyển tiếp còn gắn thư mục Host cũ chưa hỗ trợ đích này.

Khai báo trên Portainer Server và khởi động lại. Với Compose cơ sở, ví dụ cho environment 2 như sau.

```dotenv
PORTAINER_VECTOR_HOT_RELOAD=2
PORTAINER_LOG_EXPORT_ELASTICSEARCH_TARGETS='[{"EnvironmentID":2,"Name":"Orders","Endpoint":"https://logs.example.org","IndexPrefix":"orders"}]'
```

[Compose overlay](compose.log-export.yaml) đọc `LOG_EXPORT_ELASTICSEARCH_TARGETS`. Mỗi environment có tối đa một mục. Danh sách tối đa 128 mục. Dùng HTTPS, không kèm thông tin đăng nhập, query hay fragment. IndexPrefix dài 1–63 ký tự, bắt đầu bằng chữ thường ASCII hoặc số, có thể dùng thêm gạch nối và gạch dưới. Một mục không hợp lệ sẽ vô hiệu hóa danh sách Elasticsearch. Khi thay đổi đích, dừng rule cũ trước rồi xác nhận lại đích mới.

## Gửi và đối soát

1. Mở **Log mappings → Collectors**, cài hoặc đồng bộ Vector. Kiểm tra trạng thái đang chạy và phiên bản cấu hình.
2. Mở stack hoặc container → **Log export → Elasticsearch indexing**. Chọn service và parser tự động, JSON hoặc PostgreSQL jsonlog. Có thể sao chép bộ lọc đã lưu hoặc đặt điều kiện riêng với parser có cấu trúc. Kiểm tra phạm vi vì SQL có thể chứa dữ liệu nhạy cảm.
3. Chọn **Start sending to Elasticsearch**. Loki và Elasticsearch có thể dùng hai bộ lọc khác nhau. Mỗi đích có quy tắc và trạng thái riêng. Xem mapping ngược về nguồn trong **Log mappings**.
4. Sau khi đồng bộ, tạo sự kiện có ID dễ nhận biết. Truy vấn `orders-env-2-*` theo `@timestamp`, đối chiếu cả dòng được phép và dòng phải loại. Trong Grafana, có thể tạo datasource Elasticsearch với mẫu index này và trường thời gian `@timestamp`. Cấu hình quyền đọc riêng tại Grafana.
5. Khi cần dừng, dừng rule tương ứng và chờ xác nhận. Quản lý thời gian lưu qua index template và ILM trên Elasticsearch. Portainer không tự cài chính sách xóa index.

Vector dùng Bulk v8, index theo ngày UTC dạng `orders-env-2-YYYY.MM.DD`. Mỗi sự kiện sau transform có UUID dùng làm `_id` để retry cùng lô. Đọc lại nguồn có thể tạo ID mới. Lô tối đa 1 MiB hoặc 2 giây. Theo dõi hàng đợi và lỗi ghi từng mục. Có thể thêm `"Elasticsearch":{"DiskMiB":300,"WhenFull":"block"}` vào mục host trong [PORTAINER_VECTOR_STORAGE](LOG-VECTOR-11H.md) khi chuẩn bị collector. Kiểm tra dung lượng trước khi bật.

Bài thử dùng Vector thật và bộ nhận Bulk giả lập để kiểm tra index, thời gian, ID và bộ lọc App A. Cần kiểm tra HTTPS, phân quyền, mapping trường, phản hồi từng mục và ILM trên cluster đích trước khi triển khai rộng.
