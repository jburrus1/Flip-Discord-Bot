using Backend.Data;
using Backend.Models;
using Microsoft.EntityFrameworkCore;

namespace Backend.Services;

public class AnalyticsService
{
    private readonly DiscordDbContext _dbContext;

    public AnalyticsService(DiscordDbContext dbContext)
    {
        _dbContext = dbContext;
    }
    
    public async Task<List<MessagesActivity>> GetMessagesActivityAsync(string serverId, DateTime start, DateTime end, string interval,
        TimeZoneInfo? timeZone = null)
    {
        if (interval is not ("hour" or "day" or "week" or "month" or "year"))
        {
            throw new ArgumentException("Invalid interval", nameof(interval));
        }

        if (start >= end)
        {
            return [];
        }

        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        var lastInstant = end.AddTicks(-1);
        if (interval == "hour")
        {
            var minuteOffset = timeZone is not null ? start.Minute : 0;
            var counts = await query.Select(m => m.Timestamp.UtcDateTime.AddMinutes(-minuteOffset))
                .GroupBy(timestamp => new { timestamp.Year, timestamp.Month, timestamp.Day, timestamp.Hour })
                .Select(g => new { g.Key, Count = g.Count() })
                .ToListAsync();

            var activities = counts.ToDictionary(bucket =>
                new DateTime(bucket.Key.Year, bucket.Key.Month, bucket.Key.Day, bucket.Key.Hour,
                    minuteOffset, 0, DateTimeKind.Utc), bucket => bucket.Count);
            var firstHour = start.Date.AddHours(start.Hour).AddMinutes(minuteOffset);
            var lastHour = firstHour.AddHours((lastInstant - firstHour).Ticks / TimeSpan.TicksPerHour);
            return FillMissingIntervals(activities, firstHour, lastHour, interval);
        }

        var firstDay = start.Date;
        var lastDay = lastInstant.Date;
        var dates = query.Select(m => m.Timestamp.Date);
        if (timeZone is not null)
        {
            var ianaId = TimeZoneInfo.TryConvertWindowsIdToIanaId(timeZone.Id, out var convertedId)
                ? convertedId
                : timeZone.Id;
            dates = query.Select(m => TimeZoneInfo.ConvertTimeBySystemTimeZoneId(m.Timestamp.UtcDateTime, ianaId).Date);
            firstDay = TimeZoneInfo.ConvertTimeFromUtc(start, timeZone).Date;
            lastDay = TimeZoneInfo.ConvertTimeFromUtc(lastInstant, timeZone).Date;
        }

        var dailyCounts = await dates.GroupBy(date => date)
            .Select(g => new MessagesActivity(g.Key, g.Count()))
            .ToListAsync();

        var calendarCounts = dailyCounts.GroupBy(day => GetCalendarBucketStart(day.Timestamp, interval))
            .ToDictionary(bucket => bucket.Key, bucket => bucket.Sum(day => day.Count));
        return FillMissingIntervals(calendarCounts, GetCalendarBucketStart(firstDay, interval),
            GetCalendarBucketStart(lastDay, interval), interval);
    }

    public async Task<List<ChannelActivity>> GetChannelActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var query = _dbContext.Messages.Where(m =>
            m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end);
        var activities = new List<ChannelActivity>();
        var grouped = query.GroupBy(m => m.Channel).Select(g =>
            new ChannelActivity(
                g.Key.Name,
                g.Key.Id,
                g.Count()));
        activities = await grouped.ToListAsync();
        return FillMissingChannels(activities);
    }

    public async Task<List<UserActivity>> GetUserActivityAsync(string serverId, DateTime start, DateTime end)
    {
        var activities = await _dbContext.Messages
            .Where(m => m.Channel.ServerId == serverId && m.Timestamp >= start && m.Timestamp < end)
            .GroupBy(m => new { m.AuthorId, m.Author.Username })
            .Select(g => new UserActivity(g.Key.Username, g.Key.AuthorId, g.Count()))
            .ToListAsync();

        var members = await _dbContext.ServerMembers
            .Where(m => m.ServerId == serverId)
            .Select(m => new UserActivity(m.User.Username, m.UserId, 0))
            .ToListAsync();

        return activities.UnionBy(members, activity => activity.Id).ToList();
    }
    
    private static DateTime GetCalendarBucketStart(DateTime date, string interval)
    {
        return interval switch
        {
            "week" => date.AddDays(-(((int)date.DayOfWeek + 6) % 7)),
            "month" => new DateTime(date.Year, date.Month, 1, 0, 0, 0, date.Kind),
            "year" => new DateTime(date.Year, 1, 1, 0, 0, 0, date.Kind),
            _ => date
        };
    }

    private static List<MessagesActivity> FillMissingIntervals(
        Dictionary<DateTime, int> counts, DateTime firstBucket, DateTime lastBucket, string interval)
    {
        var filled = new List<MessagesActivity>();
        var bucket = firstBucket;
        while (bucket <= lastBucket)
        {
            filled.Add(new MessagesActivity(bucket, counts.GetValueOrDefault(bucket)));
            if (bucket == lastBucket)
            {
                break;
            }

            bucket = interval switch
            {
                "hour" => bucket.AddHours(1),
                "week" => bucket.AddDays(7),
                "month" => bucket.AddMonths(1),
                "year" => bucket.AddYears(1),
                _ => bucket.AddDays(1)
            };
        }

        return filled;
    }

    private List<ChannelActivity> FillMissingChannels(
        List<ChannelActivity> activities)
    {
        var activitiesDict = activities.ToDictionary(a => a.Id);
        var filled = new List<ChannelActivity>();
        foreach (var channel in _dbContext.Channels)
        {
            if (activitiesDict.TryGetValue(channel.Id, out var curActivity))
            {
                filled.Add(curActivity);
            }
            else
            {
                filled.Add(new ChannelActivity(channel.Name, channel.Id, 0));
            }
        }
        return filled;
    }
}
