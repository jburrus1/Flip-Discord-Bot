namespace Frontend.Models;

public class MessagesActivity
{
    public DateTime Timestamp { get; set; }
    public int Count { get; set; }
    
    public MessagesActivity(DateTime timestamp, int count)
    {
        Timestamp = timestamp;
        Count = count;
    }
}